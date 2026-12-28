package me.yetone.alma.threads

import android.os.SystemClock
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.ui.Modifier
import androidx.compose.ui.test.SemanticsNodeInteraction
import androidx.compose.ui.test.hasScrollToIndexAction
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onFirst
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performScrollToIndex
import androidx.compose.ui.test.performTouchInput
import androidx.test.ext.junit.runners.AndroidJUnit4
import me.yetone.alma.agents.AgentsHomeStats
import me.yetone.alma.agents.AgentsHomeView
import me.yetone.alma.agents.AgentsModel
import me.yetone.alma.agents.HerdrSnapshot
import me.yetone.alma.app.AppModel
import me.yetone.alma.app.LocalApp
import me.yetone.alma.chat.ChatThread
import me.yetone.alma.design.LocalDark
import me.yetone.alma.design.NavPath
import me.yetone.alma.design.NavStack
import me.yetone.alma.design.ProvideGlass
import me.yetone.alma.design.Theme
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.support.Defaults
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import java.time.Instant

/** A row moved just as the thumb came down on it (X: @typebymarco,
 *  postmortem/621): no row changes places while a finger is on the list. */
@RunWith(AndroidJUnit4::class)
class ListHandTest {
    @get:Rule val rule = createComposeRule()

    private val now = Instant.now()

    private fun chat(i: Int, minutesAgo: Int) = ChatThread.from(JsonValue.of(
        "id" to "t$i", "title" to "Chat $i",
        "createdAt" to now.minusSeconds(90_000).toString(), "updatedAt" to now.minusSeconds(minutesAgo * 60L).toString(),
        "metadata" to emptyMap<String, Any?>(),
    ))!!

    private fun shown(title: String) = rule.onAllNodesWithText(title, substring = true).fetchSemanticsNodes().isNotEmpty()
    private fun top(title: String) = rule.onAllNodesWithText(title).onFirst().fetchSemanticsNode().positionInRoot.y

    /** The clock of the test and the one on the wall, both. */
    private fun pass(ms: Long) {
        val end = SystemClock.uptimeMillis() + ms
        while (SystemClock.uptimeMillis() < end) {
            rule.mainClock.advanceTimeBy(48)
            rule.waitForIdle()
            Thread.sleep(16)
        }
    }

    /** Lifts without a tap: the finger scrolled a little first. */
    private fun SemanticsNodeInteraction.dragAndHold() = performTouchInput {
        down(center)
        repeat(6) { moveBy(androidx.compose.ui.geometry.Offset(0f, -12f), delayMillis = 40) }
    }

    @Test fun theChatListStandsUnderAFinger() {
        Defaults.set("home.personal", "false")
        Defaults.set("threads.layout", "recents")
        val app = AppModel()
        app.devSeedThreads((0 until 60).map { chat(it, it + 1) }, emptyList())
        rule.setContent {
            CompositionLocalProvider(LocalDark provides false, LocalApp provides app) { ProvideGlass { ThreadsView(app) } }
        }
        pass(1_000)
        val list = rule.onNodeWithTag("threadsList")
        assertTrue(shown("Chat 5") && !shown("Chat 59"))
        list.dragAndHold()
        pass(100)
        val y = top("Chat 5")
        // The last chat replies: it goes to the top.
        rule.runOnIdle { app.devSeedThreads(listOf(chat(59, 0)) + (0 until 59).map { chat(it, it + 1) }, emptyList()) }
        pass(2_500)
        assertEquals("a row moved under the finger", y, top("Chat 5"), 1f)
        list.performTouchInput { advanceEventTime(200); up() }
        rule.waitForIdle()
        pass(300)
        assertEquals("moved as the reader aimed", y, top("Chat 5"), 1f)
        pass(1_200)
        assertTrue("the list never caught up: $y, ${top("Chat 5")}", top("Chat 5") > y + 20f)

        // Left alone, a change shows as it did before.
        val then = top("Chat 5")
        rule.runOnIdle { app.devSeedThreads(listOf(chat(58, 0), chat(59, 0)) + (0 until 58).map { chat(it, it + 1) }, emptyList()) }
        pass(700)
        assertTrue(top("Chat 5") > then + 20f)
    }

    private object NoBackend : Backend {
        override val displayName = "test"
        override val isEncrypted = false
        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse = throw IllegalStateException("offline")
        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?) = throw IllegalStateException("offline")
        override suspend fun socket(path: String): BackendSocket = throw IllegalStateException("offline")
        override suspend fun shutdown() {}
    }

    /** `asking` waits on you and leads the list. */
    private fun agents(asking: Int?) = HerdrSnapshot.from(JsonValue.of(
        "workspaces" to JsonValue.Arr(listOf(JsonValue.of("workspace_id" to "w1", "label" to "alma"))),
        "tabs" to JsonValue.Arr((0 until 60).map { i ->
            JsonValue.of("tab_id" to "t$i", "workspace_id" to "w1", "label" to "Task $i", "agent_status" to if (i == asking) "blocked" else "idle")
        }),
        "panes" to JsonValue.Arr((0 until 60).map { i ->
            JsonValue.of(
                "pane_id" to "p$i", "workspace_id" to "w1", "tab_id" to "t$i", "agent" to "claude", "agent_status" to if (i == asking) "blocked" else "idle",
                "cwd" to "/Users/me/alma", "last_active" to now.toEpochMilli() - i * 60_000L,
            )
        }),
    ))

    @Test fun theAgentsListStandsUnderAFinger() {
        val app = AppModel()
        lateinit var model: AgentsModel
        rule.setContent {
            val scope = rememberCoroutineScope()
            model = remember { AgentsModel(NoBackend, scope).also { it.devShow(agents(null)); app.devUseAgents(it) } }
            CompositionLocalProvider(LocalDark provides false, LocalApp provides app) {
                NavStack(remember { NavPath() }, root = { AgentsHomeView() }) { Box(Modifier.fillMaxSize().background(Theme.Surface.background)) }
            }
        }
        pass(1_000)
        val list = rule.onNode(hasScrollToIndexAction())
        assertTrue(shown("Task 3") && !shown("Task 59"))
        list.dragAndHold()
        pass(100)
        val y = top("Task 3")
        rule.runOnIdle { model.devShow(agents(59)) }
        pass(300)
        val bodies = AgentsHomeStats.bodies
        repeat(5) { n -> rule.runOnIdle { model.devShow(agents(58 - n)) }; pass(100) }
        assertEquals("built again under the finger", bodies, AgentsHomeStats.bodies)
        assertEquals("a row moved under the finger", y, top("Task 3"), 1f)
        rule.runOnIdle { model.devShow(agents(59)) }
        list.performTouchInput { advanceEventTime(200); up() }
        rule.waitForIdle()
        pass(300)
        assertEquals("moved as the reader aimed", y, top("Task 3"), 1f)
        pass(1_200)
        assertTrue("the list never caught up", AgentsHomeStats.bodies > bodies)
        list.performScrollToIndex(0)
        pass(1_200)
        assertTrue("the asking agent isn't on top", shown("Task 59"))
        val then = top("Task 3")
        rule.runOnIdle { model.devShow(agents(null)) }
        pass(700)
        assertTrue("a change no longer shows", !shown("Task 59") && top("Task 3") < then - 20f)
    }
}
