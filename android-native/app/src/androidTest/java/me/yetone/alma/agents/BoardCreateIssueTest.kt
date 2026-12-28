package me.yetone.alma.agents

import androidx.compose.ui.test.hasSetTextAction
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import androidx.compose.ui.test.performTextInput
import androidx.test.ext.junit.runners.AndroidJUnit4
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import me.yetone.alma.networking.AlmaApi
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import java.util.concurrent.CopyOnWriteArrayList

@RunWith(AndroidJUnit4::class)
class BoardCreateIssueTest {
    @get:Rule val rule = createComposeRule()

    private val typed = "Use as many subagents as the system can take."
    private val board = JsonValue.of(
        "id" to "b1", "name" to "Alma", "counts" to JsonValue.of("doing" to 1),
        "issueRemote" to JsonValue.of("provider" to "github", "host" to "github.com", "repo" to "acme/app"),
    )

    private inner class Server : Backend {
        val writes = CopyOnWriteArrayList<String>()
        @Volatile var text = ""
        private fun card() = JsonValue.of("id" to "c1", "boardId" to "b1", "title" to "Better graphics", "column" to "doing", "order" to 0.0, "body" to text)
        override val displayName = "test"
        override val isEncrypted = false
        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse {
            val answer = when ("$method $path") {
                "GET /api/boards" -> JsonValue.of("boards" to JsonValue.Arr(listOf(board)))
                "GET /api/boards/b1" -> JsonValue.of("board" to board, "cards" to JsonValue.Arr(listOf(card())))
                "PATCH /api/boards/cards/c1" -> {
                    text = JsonValue.parse(body!!)!!["body"]!!.string!!
                    writes += "save"
                    JsonValue.of("card" to card())
                }
                "POST /api/boards/cards/c1/issue" -> {
                    writes += "issue with $text"
                    JsonValue.of("card" to card())
                }
                else -> return HttpResponse(404, emptyMap(), "{}".toByteArray())
            }
            return HttpResponse(200, mapOf("content-type" to "application/json"), answer.encoded())
        }
        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?) = throw IllegalStateException("offline")
        override suspend fun socket(path: String): BackendSocket = throw IllegalStateException("offline")
        override suspend fun shutdown() {}
    }

    @Test fun issueHasTheTypedText() {
        val server = Server()
        val ui = BoardUi(BoardColumn.Doing)
        val store = BoardStore(CoroutineScope(SupervisorJob() + Dispatchers.Main))
        rule.setContent { BoardScreen(AlmaApi(server), store, "b1", HerdrSnapshot.empty, {}, {}, {}, ui) }
        rule.waitUntil(15_000) { rule.onAllNodes(hasText("Better graphics", substring = true)).fetchSemanticsNodes().isNotEmpty() }
        rule.runOnIdle { ui.open = "c1" }
        rule.waitUntil(10_000) { rule.onAllNodes(hasText("Create Issue")).fetchSemanticsNodes().isNotEmpty() }
        rule.onAllNodes(hasSetTextAction())[1].performTextInput(typed)
        rule.onNodeWithText("Create Issue").performScrollTo().performClick()
        rule.waitUntil(5_000) { server.writes.any { it.startsWith("issue") } }
        assertEquals(listOf("save", "issue with $typed"), server.writes.toList())
    }
}
