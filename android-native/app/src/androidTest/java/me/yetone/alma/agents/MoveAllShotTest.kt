package me.yetone.alma.agents

import android.graphics.Bitmap
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onAllNodesWithContentDescription
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onFirst
import androidx.compose.ui.test.performClick
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import me.yetone.alma.app.AppModel
import me.yetone.alma.app.LocalApp
import me.yetone.alma.design.LocalDark
import me.yetone.alma.design.NavPath
import me.yetone.alma.design.NavStack
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.support.Defaults
import me.yetone.alma.support.JsonValue
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import java.io.File

/** Moving every chat between the herdr TUI and Herdr Core asks first, and
 *  there is a way back (X: @darkodeve). */
@RunWith(AndroidJUnit4::class)
class MoveAllShotTest {
    @get:Rule val rule = createComposeRule()

    private val asked = mutableListOf<String>()

    private val fake = object : Backend {
        override val displayName = "test"
        override val isEncrypted = false
        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse {
            val answer = when ("$method $path") {
                "POST /api/herdr/migrate" -> """{"type":"migrate","legacy":0,"core":"running","on_core":3,"state":{"running":false,"total":3,"done":3,"moved":3,"finished_at":1}}"""
                "POST /api/herdr/move-to-tui" -> """{"type":"migrate","legacy":2,"core":"running","on_core":1,"stay":true,"back":{"running":false,"total":3,"done":3,"moved":2,"finished_at":1,"skipped":[{"pane_id":"p1","title":"Fix the archive","reason":"busy"}]}}"""
                else -> throw IllegalStateException("offline")
            }
            synchronized(asked) { asked += "$path ${body?.decodeToString().orEmpty()}" }
            return HttpResponse(200, mapOf("content-type" to "application/json"), answer.toByteArray())
        }
        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?) = throw IllegalStateException("offline")
        override suspend fun socket(path: String): BackendSocket = throw IllegalStateException("offline")
        override suspend fun shutdown() {}
    }

    private val snapshot = HerdrSnapshot.from(
        JsonValue.of(
            "workspaces" to JsonValue.Arr((0..2).map { JsonValue.of("workspace_id" to "w$it", "label" to "space-$it", "tab_count" to 1) }),
            "tabs" to JsonValue.Arr((0..2).map { JsonValue.of("tab_id" to "t$it", "workspace_id" to "w$it", "label" to "Chat $it", "agent_status" to "done") }),
            "panes" to JsonValue.Arr(
                (0..2).map {
                    JsonValue.of(
                        "pane_id" to "p$it", "workspace_id" to "w$it", "tab_id" to "t$it", "agent" to "claude", "agent_status" to "done",
                        "turn_title" to "Turn $it", "cwd" to "/Users/me/space-$it", "last_active" to System.currentTimeMillis() - (it + 1) * 600_000L,
                    )
                },
            ),
        ),
    )

    private fun shot(name: String) {
        rule.waitForIdle()
        val dir = InstrumentationRegistry.getInstrumentation().targetContext.getExternalFilesDir("lt-shots")!!
        val bmp = InstrumentationRegistry.getInstrumentation().uiAutomation.takeScreenshot()
        File(dir, "$name.png").outputStream().use { bmp.compress(Bitmap.CompressFormat.PNG, 100, it) }
    }

    private fun shown(text: String) = rule.onAllNodesWithText(text, useUnmergedTree = true)
    private fun wait(text: String) = rule.waitUntil(20_000) { shown(text).fetchSemanticsNodes().isNotEmpty() }
    private fun gone(text: String) = rule.waitUntil(20_000) { shown(text).fetchSemanticsNodes().isEmpty() }

    private val closed = Defaults.string("agents.migrateClosed")
    @Before fun open() = Defaults.set("agents.migrateClosed", "")
    @After fun restore() = Defaults.set("agents.migrateClosed", closed.orEmpty())

    @Test fun movingEverythingAsksFirstAndGoesBack() {
        val app = AppModel()
        var dark by mutableStateOf(false)
        rule.setContent {
            CompositionLocalProvider(LocalDark provides dark, LocalApp provides app) {
                val scope = rememberCoroutineScope()
                remember {
                    AgentsModel(fake, scope).also {
                        it.devShow(snapshot)
                        it.devMigration(JsonValue.parse("""{"type":"migrate","legacy":3,"core":"running"}""")!!)
                        app.devUseAgents(it, asBackend = true)
                    }
                }
                NavStack(remember { NavPath() }, root = { AgentsHomeView() }) {}
            }
        }
        wait("Move to Herdr Core…")
        shot("move-1-note")
        shown("Move to Herdr Core…").onFirst().performClick()
        wait("Move 3 chats to Herdr Core?")
        shot("move-2-asks")
        shown("Cancel").onFirst().performClick()
        gone("Move 3 chats to Herdr Core?")
        assertTrue("Cancel moved the chats: $asked", asked.none { "migrate" in it })
        shown("Move to Herdr Core…").onFirst().performClick()
        wait("Move 3 chats to Herdr Core?")
        shown("Move").onFirst().performClick()
        wait("Every chat is on Herdr Core")
        wait("Move back…")
        shot("move-3-moved")
        rule.runOnIdle { dark = true }
        rule.onAllNodesWithContentDescription("More", useUnmergedTree = true).onFirst().performClick()
        wait("Move All to herdr TUI…")
        shot("back-1-menu")
        shown("Move All to herdr TUI…").onFirst().performClick()
        wait("Move 3 chats to the herdr TUI?")
        shot("back-2-asks")
        shown("Move").onFirst().performClick()
        wait("Moved 2 to the herdr TUI")
        shot("back-3-moved")
        assertEquals(1, asked.count { it.startsWith("/api/herdr/move-to-tui") && "\"all\":true" in it.replace(" ", "") })
    }
}
