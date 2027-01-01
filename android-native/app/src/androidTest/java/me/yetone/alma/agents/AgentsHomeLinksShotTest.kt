package me.yetone.alma.agents

import android.graphics.Bitmap
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import kotlinx.coroutines.runBlocking
import me.yetone.alma.app.AppModel
import me.yetone.alma.app.LocalApp
import me.yetone.alma.design.LocalDark
import me.yetone.alma.design.NavPath
import me.yetone.alma.design.NavStack
import me.yetone.alma.networking.AlmaApi
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.support.Defaults
import me.yetone.alma.support.JsonValue
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import java.io.File

/** The boards and the legion under the workspaces: on the cards' last line,
 *  beside "N more", and on one line of their own under the chips. */
@RunWith(AndroidJUnit4::class)
class AgentsHomeLinksShotTest {
    @get:Rule val rule = createComposeRule()

    private object Fake : Backend {
        override val displayName = "test"
        override val isEncrypted = false
        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse {
            val answer = when ("$method $path") {
                "GET /api/boards" -> """{"boards":[{"id":"b1","name":"Alma release"},{"id":"b2","name":"Website"}]}"""
                "GET /api/legion/squads" -> """{"squads":[{"id":"s1","name":"Web","cwd":"/Users/me/web","slots":[]}]}"""
                else -> throw IllegalStateException("offline")
            }
            return HttpResponse(200, mapOf("content-type" to "application/json"), answer.toByteArray())
        }
        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?) = throw IllegalStateException("offline")
        override suspend fun socket(path: String): BackendSocket = throw IllegalStateException("offline")
        override suspend fun shutdown() {}
    }

    private fun snapshot(spaces: Int) = HerdrSnapshot.from(
        JsonValue.of(
            "workspaces" to JsonValue.Arr((0 until spaces).map { JsonValue.of("workspace_id" to "w$it", "label" to "space-$it", "tab_count" to 1) }),
            "tabs" to JsonValue.Arr((0 until spaces).map { JsonValue.of("tab_id" to "t$it", "workspace_id" to "w$it", "label" to "Chat $it", "agent_status" to "done") }),
            "panes" to JsonValue.Arr(
                (0 until spaces).map {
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
        val dir = InstrumentationRegistry.getInstrumentation().targetContext.getExternalFilesDir("agents-links")!!
        val bmp = InstrumentationRegistry.getInstrumentation().uiAutomation.takeScreenshot()
        File(dir, "$name.png").outputStream().use { bmp.compress(Bitmap.CompressFormat.PNG, 100, it) }
    }

    private val style = Defaults.string("agents.workspaceStyle")

    @After fun restore() = Defaults.set("agents.workspaceStyle", style ?: WorkspaceStyle.Title.raw)

    @Test fun linksShareOneLine() {
        val path = NavPath()
        val app = AppModel()
        var dark by mutableStateOf(false)
        // The workspaces' style and how many there are.
        var case by mutableStateOf("cards" to 9)
        runBlocking { app.boards.refreshList(AlmaApi(Fake)) }
        rule.setContent {
            CompositionLocalProvider(LocalDark provides dark, LocalApp provides app) {
                key(case) {
                    val scope = rememberCoroutineScope()
                    remember {
                        Defaults.set("agents.workspaceStyle", case.first)
                        AgentsModel(Fake, scope).also { it.devShow(snapshot(case.second)); app.devUseAgents(it, asBackend = true) }
                    }
                    NavStack(path, root = { AgentsHomeView() }) {}
                }
            }
        }
        val legion = me.yetone.alma.legion.LegionL.title
        fun middle(text: String) = rule.onNodeWithText(text, useUnmergedTree = true).fetchSemanticsNode().boundsInRoot.center.y
        for ((name, c) in listOf("cards" to ("cards" to 9), "cards-few" to ("cards" to 3), "chips" to ("chips" to 9))) for (d in listOf(true, false)) {
            rule.runOnIdle { dark = d; case = c }
            rule.waitUntil(20_000) { rule.onAllNodesWithText(legion, useUnmergedTree = true).fetchSemanticsNodes().isNotEmpty() }
            shot("$name-${if (d) "dark" else "light"}")
            assertEquals(middle("Boards"), middle(legion), 2f)
            val more = rule.onAllNodesWithText(" more", substring = true, useUnmergedTree = true).fetchSemanticsNodes()
            assertEquals("$name: N more", name == "cards", more.isNotEmpty())
            if (name == "cards") assertEquals(middle("Boards"), more.first().boundsInRoot.center.y, 4f)
        }
        rule.onNodeWithText("Boards", useUnmergedTree = true).performClick()
        rule.waitForIdle()
        assertTrue("Boards opened ${path.ids}", path.ids.lastOrNull() == AgentRoute.BOARDS)
    }
}
