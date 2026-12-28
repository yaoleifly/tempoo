package me.yetone.alma.agents

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.test.hasContentDescription
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performTextInput
import androidx.test.ext.junit.runners.AndroidJUnit4
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import me.yetone.alma.app.AppModel
import me.yetone.alma.app.LocalApp
import me.yetone.alma.design.ProvideGlass
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.relay.RelayResponseHead
import me.yetone.alma.relay.TunnelBody
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith

/** A multiple-choice question's "Type something" row being written in: the
 *  card keeps only the question and that row, so the keyboard covers
 *  nothing, and its hide button brings the choices and Submit back, the
 *  words kept for the row's next tap. */
@RunWith(AndroidJUnit4::class)
class AskTypeKeyboardTest {
    @get:Rule val rule = createComposeRule()

    private val screen = """
         ←  ☐ Pages  ✔ Submit  →

        Which pages should list sponsors?

        ❯ 1. [ ] Home
             ${'$'}2000/mo, it is 8th in line
          2. [✔] In-app
          3. [✔] README
          4. [ ] Plugins page
          5. [ ] Type something
             Submit

        Enter to select · Tab/Arrow keys to navigate · Esc to cancel
    """.trimIndent()

    private inner class FakeMac : Backend {
        override val displayName = "Mac mini"
        override val isEncrypted = false
        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse {
            val call = body?.let { JsonValue.parse(it) }
            val result: JsonValue = if (call?.get("method")?.string == "pane.read") {
                val row = screen.lines().indexOfFirst { "❯" in it }
                JsonValue.Obj(mapOf("read" to JsonValue.Obj(mapOf(
                    "text" to JsonValue.Str(screen),
                    "cursor" to JsonValue.Obj(mapOf("row" to JsonValue.Num(row.toDouble()), "col" to JsonValue.Num(2.0), "visible" to JsonValue.Bool(true))),
                ))))
            } else JsonValue.Null
            return HttpResponse(200, mapOf("content-type" to "application/json"), JsonValue.Obj(mapOf("result" to result)).encoded())
        }
        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?): Pair<RelayResponseHead, TunnelBody> = error("no streams here")
        override suspend fun socket(path: String): BackendSocket = error("no sockets here")
        override suspend fun shutdown() {}
    }

    private val pane = HerdrPane(
        id = "w1:p1", workspaceID = "w1", tabID = "w1:t1", cwd = "/tmp/site", agent = "claude",
        title = "Site", agentStatus = AgentStatus.Blocked, sessionAgent = "claude", sessionKind = null,
        blockedKind = "ask",
    )

    private fun count(matcher: androidx.compose.ui.test.SemanticsMatcher) = rule.onAllNodes(matcher).fetchSemanticsNodes().size

    /** The button: the step row up top has a Submit of its own. */
    private val submit = hasText("Submit") and hasTestTag("promptTab.1").not()

    @Test fun keyboardLetsGo() {
        val agents = AgentsModel(FakeMac(), CoroutineScope(SupervisorJob() + Dispatchers.Main))
        rule.setContent {
            CompositionLocalProvider(LocalApp provides AppModel()) { ProvideGlass {
                Box(Modifier.fillMaxSize().statusBarsPadding(), contentAlignment = Alignment.BottomCenter) {
                    AgentPromptBanner(agents, pane)
                }
            } }
        }
        rule.waitUntil(10_000) { count(hasText("Type something")) > 0 }
        assertTrue(count(submit) > 0)

        rule.onNodeWithText("Type something").performClick()
        rule.waitUntil(5_000) { count(hasTestTag("promptDraft")) > 0 }
        assertEquals("the other choices stayed under the keyboard", 0, count(hasText("Home")))
        assertEquals("Submit stayed under the keyboard", 0, count(submit))
        rule.onNodeWithTag("promptDraft").performTextInput("Footer")

        rule.onNodeWithContentDescription("Hide Keyboard").performClick()
        rule.waitUntil(5_000) { count(hasText("Home")) > 0 }
        assertTrue("Submit didn't come back", count(submit) > 0)
        assertEquals(0, count(hasTestTag("promptDraft")))
        assertEquals(0, count(hasContentDescription("Hide Keyboard")))

        // Back in, with the keyboard still on its way out: what was written
        // is still there.
        rule.onNodeWithText("Type something").performClick()
        rule.waitUntil(5_000) { count(hasTestTag("promptDraft")) > 0 }
        assertTrue("the words were lost", count(hasTestTag("promptDraft") and hasText("Footer")) > 0)
    }
}
