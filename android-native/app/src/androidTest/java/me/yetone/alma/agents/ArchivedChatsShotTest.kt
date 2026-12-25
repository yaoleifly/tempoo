package me.yetone.alma.agents

import android.graphics.Bitmap
import androidx.activity.ComponentActivity
import androidx.activity.enableEdgeToEdge
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.hasSetTextAction
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performTextInput
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import me.yetone.alma.app.AppModel
import me.yetone.alma.app.LocalApp
import me.yetone.alma.design.LocalDark
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.support.JsonValue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import java.io.File

/** The Archived page has no auto-archive switch and no Advanced settings,
 *  even against a computer that still sends the old ones (postmortem/356):
 *  only the list, to reopen or forget. Shots in archive-shots/. */
@RunWith(AndroidJUnit4::class)
class ArchivedChatsShotTest {
    @get:Rule val rule = createAndroidComposeRule<ComponentActivity>()

    private open class OldComputer : Backend {
        private val now = System.currentTimeMillis()
        private fun chat(id: String, title: String, agent: String, ws: String, label: String, hoursAgo: Int) = JsonValue.of(
            "id" to id, "archived_at" to (now - hoursAgo * 3_600_000L), "reason" to "manual",
            "workspace_id" to ws, "workspace" to label, "tab" to "", "title" to title,
            "agent" to agent, "session" to "s-$id", "cwd" to "/Users/me/$label", "args" to JsonValue.Arr(emptyList()),
        )
        override val displayName = "test"
        override val isEncrypted = false
        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse {
            if (!path.startsWith("/api/herdr/archive")) return HttpResponse(404, emptyMap(), "{}".toByteArray())
            val json = JsonValue.of(
                "settings" to JsonValue.of("enabled" to true, "max_tabs" to 6, "idle_hours" to 3, "sleep_enabled" to true, "sleep_minutes" to 30),
                "chats" to JsonValue.Arr(listOf(
                    chat("a", "Release checklist for 0.4", "claude", "w1", "alma", 2),
                    chat("b", "Fix the flaky upload test", "codex", "w1", "alma", 26),
                    chat("c", "Pricing page copy", "claude", "w2", "website", 72),
                )),
            )
            return HttpResponse(200, mapOf("content-type" to "application/json"), json.encoded())
        }
        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?) = throw IllegalStateException("offline")
        override suspend fun socket(path: String): BackendSocket = throw IllegalStateException("offline")
        override suspend fun shutdown() {}
    }

    /** A computer with enough archived chats for the search field, which
     *  finds one of them by what was said in it. */
    private class ManyChats : OldComputer() {
        private val now = System.currentTimeMillis()
        private fun chat(id: String, title: String, agent: String, ws: String, label: String, hoursAgo: Int) = JsonValue.of(
            "id" to id, "archived_at" to (now - hoursAgo * 3_600_000L), "reason" to "manual",
            "workspace_id" to ws, "workspace" to label, "tab" to "", "title" to title, "agent" to agent,
        )
        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse {
            val json = if (path == "/api/herdr/archive/search") JsonValue.of(
                "hits" to JsonValue.Arr(listOf(JsonValue.of("id" to "d", "snippet" to "…so the upload moves to the next version, and the notes say why in one line…"))),
                "cut" to true,
            ) else JsonValue.of("chats" to JsonValue.Arr(listOf(
                chat("a", "Release checklist for 0.4", "claude", "w1", "alma", 2),
                chat("b", "Fix the flaky upload test", "codex", "w1", "alma", 26),
                chat("c", "Pricing page copy", "claude", "w2", "website", 72),
                chat("d", "Draft the announcement", "codex", "w2", "website", 90),
            )))
            return HttpResponse(200, mapOf("content-type" to "application/json"), json.encoded())
        }
    }

    private fun save(name: String) {
        rule.waitForIdle()
        Thread.sleep(700)
        val dir = InstrumentationRegistry.getInstrumentation().targetContext.getExternalFilesDir("archive-shots")!!
        val bmp = InstrumentationRegistry.getInstrumentation().uiAutomation.takeScreenshot()
        File(dir, "$name.png").outputStream().use { bmp.compress(Bitmap.CompressFormat.PNG, 100, it) }
    }

    @Test fun noAutoArchiveSettings() {
        val app = AppModel()
        val computer = OldComputer()
        app.useBackendForTesting(computer)
        app.useAgentsForTesting(AgentsModel(computer, CoroutineScope(SupervisorJob() + Dispatchers.Main)))
        var dark by mutableStateOf(false)
        rule.setContent {
            CompositionLocalProvider(LocalApp provides app, LocalDark provides dark) { ArchivedChatsView() }
        }
        rule.waitUntil(10_000) { rule.onAllNodes(hasText("Release checklist for 0.4")).fetchSemanticsNodes().isNotEmpty() }
        for (gone in listOf("Archive idle chats automatically", "Advanced", "Tabs per workspace", "Idle for")) {
            rule.onNodeWithText(gone, substring = true).assertDoesNotExist()
        }
        save("archived-light")
        dark = true
        save("archived-dark")
    }

    /** The search finds a chat by its name, and one by what was said in it,
     *  with those words under its title (X: @nomad223001). */
    @Test fun searchFindsWhatWasSaid() {
        rule.runOnUiThread { // the window as AlmaActivity has it
            rule.activity.enableEdgeToEdge()
            @Suppress("DEPRECATION") rule.activity.window.setSoftInputMode(android.view.WindowManager.LayoutParams.SOFT_INPUT_ADJUST_RESIZE)
        }
        val app = AppModel()
        val computer = ManyChats()
        app.useBackendForTesting(computer)
        app.useAgentsForTesting(AgentsModel(computer, CoroutineScope(SupervisorJob() + Dispatchers.Main)))
        var dark by mutableStateOf(false)
        rule.setContent {
            CompositionLocalProvider(LocalApp provides app, LocalDark provides dark) { ArchivedChatsView() }
        }
        rule.waitUntil(10_000) { rule.onAllNodes(hasText("Release checklist for 0.4")).fetchSemanticsNodes().isNotEmpty() }
        save("search-field")
        rule.onNode(hasSetTextAction()).performTextInput("upload")
        rule.waitUntil(10_000) { rule.onAllNodes(hasText("so the upload moves", substring = true)).fetchSemanticsNodes().isNotEmpty() }
        rule.onNodeWithText("Draft the announcement").assertExists()
        rule.onNodeWithText("Fix the flaky upload test").assertExists()
        rule.onNodeWithText("Release checklist for 0.4").assertDoesNotExist()
        rule.onNodeWithText("Not everything was read", substring = true).assertExists()
        save("search-light")
        dark = true
        save("search-dark")
    }
}
