package me.yetone.alma.agents

import android.graphics.Bitmap
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.semantics.getOrNull
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.click
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onRoot
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performTouchInput
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import me.yetone.alma.app.AppModel
import me.yetone.alma.app.LocalApp
import me.yetone.alma.chat.ChatThread
import me.yetone.alma.design.LocalDark
import me.yetone.alma.design.NavPath
import me.yetone.alma.design.NavStack
import me.yetone.alma.design.ProvideGlass
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.support.Defaults
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.PairingScoped
import me.yetone.alma.threads.ThreadsView
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import java.io.File
import java.time.Instant

/** A row that others stand under has its fold button before what the row says
 *  at its end, so the galaxies, dots and times of all rows stand on one line
 *  down the list. The button only folds; the row's very end opens the chat. */
@RunWith(AndroidJUnit4::class)
class FoldBeforeStatusShotTest {
    @get:Rule val rule = createComposeRule()

    private object NoBackend : Backend {
        override val displayName = "test"
        override val isEncrypted = false
        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse = throw IllegalStateException("offline")
        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?) = throw IllegalStateException("offline")
        override suspend fun socket(path: String): BackendSocket = throw IllegalStateException("offline")
        override suspend fun shutdown() {}
    }

    /** (tab, title, status, the tab whose agent started it). */
    private val chats = listOf(
        listOf("t1", "Goal timer beside the composer", "working", null),
        listOf("t1a", "Android timer", "working", "t1"),
        listOf("t2", "Release notes", "working", null),
        listOf("t3", "Thread search", "working", null),
        listOf("t4", "Settings polish", "done", null),
        listOf("t4a", "Dark mode shots", "working", "t4"),
    )

    private val snapshot = HerdrSnapshot.from(
        JsonValue.of(
            "workspaces" to JsonValue.Arr(listOf(JsonValue.of("workspace_id" to "w1", "label" to "alma"))),
            "tabs" to JsonValue.Arr(chats.map { (id, title, status) -> JsonValue.of("tab_id" to id, "workspace_id" to "w1", "label" to title, "agent_status" to status) }),
            "panes" to JsonValue.Arr(
                chats.mapIndexed { i, (id, title, status, parent) ->
                    JsonValue.of(
                        "pane_id" to "p-$id", "workspace_id" to "w1", "tab_id" to id, "agent" to "claude", "agent_status" to status,
                        "turn_title" to title, "cwd" to "/Users/me/alma", "parent_pane_id" to parent?.let { "p-$it" },
                        "last_active" to System.currentTimeMillis() - (i + 1) * 60_000L,
                    )
                },
            ),
        ),
    )

    private fun shot(name: String) {
        rule.mainClock.advanceTimeBy(1_000)
        rule.waitForIdle()
        Thread.sleep(700)
        val dir = InstrumentationRegistry.getInstrumentation().targetContext.getExternalFilesDir("fold-before-status")!!
        val bmp = InstrumentationRegistry.getInstrumentation().uiAutomation.takeScreenshot()
        File(dir, "$name.png").outputStream().use { bmp.compress(Bitmap.CompressFormat.PNG, 100, it) }
    }

    private fun shows(text: String) = rule.onAllNodesWithText(text, useUnmergedTree = true).fetchSemanticsNodes().isNotEmpty()

    private val folds = Defaults.string(FOLDED_PARENTS_KEY)

    @Before fun unfolded() = PairingScoped.set(FOLDED_PARENTS_KEY, null, null)

    @After fun restore() = PairingScoped.set(FOLDED_PARENTS_KEY, null, folds)

    @Test fun agents() {
        val app = AppModel()
        val path = NavPath()
        var dark by mutableStateOf(false)
        rule.setContent {
            val scope = rememberCoroutineScope()
            remember { AgentsModel(NoBackend, scope).also { it.devShow(snapshot); app.devUseAgents(it) } }
            CompositionLocalProvider(LocalDark provides dark, LocalApp provides app) { NavStack(path, root = { AgentsHomeView() }) {} }
        }
        rule.waitUntil(20_000) { shows("Android timer") }
        shot("agents-open")
        val button = rule.onAllNodes(SemanticsMatcher("a fold button") { n ->
            n.config.getOrNull(SemanticsProperties.ContentDescription)?.any { it == "Hide sub-sessions" } == true
        })[0]
        button.performClick()
        rule.waitUntil(5_000) { !shows("Android timer") }
        assertEquals("the button opened the chat", emptyList<String>(), path.ids.toList())
        shot("agents-folded")
        rule.runOnIdle { dark = true }
        shot("agents-folded-dark")

        // The button leaves room for the row's galaxy after it, and a tap there is the row's.
        val seat = rule.onNodeWithContentDescription("Show sub-sessions").fetchSemanticsNode().boundsInRoot
        val width = rule.onRoot().fetchSemanticsNode().boundsInRoot.width
        val dp = rule.density.density
        assertTrue("nothing stands after the fold button (${seat.right} of $width)", seat.right < width - 34 * dp)
        rule.onRoot().performTouchInput { click(Offset(seat.right + 16 * dp, seat.center.y)) }
        rule.waitUntil(5_000) { path.ids.isNotEmpty() }
    }

    @Test fun chats() {
        val now = Instant.now()
        fun chat(id: String, title: String, minutesAgo: Long, lead: String? = null, working: Boolean = false) = ChatThread.from(JsonValue.of(
            "id" to id, "title" to title, "isGenerating" to working,
            "createdAt" to now.minusSeconds(minutesAgo * 60 + 3600).toString(), "updatedAt" to now.minusSeconds(minutesAgo * 60).toString(),
            "metadata" to if (lead != null) mapOf("leadParentId" to lead) else emptyMap<String, Any?>(),
        ))!!
        Defaults.set("home.personal", "false")
        Defaults.set("threads.layout", "recents")
        val app = AppModel()
        app.devSeedThreads(
            listOf(
                chat("c1", "Fix the iOS archive on CI", 1, working = true),
                chat("c2", "Flaky UI tests on the Mac mini", 3, lead = "c1", working = true),
                chat("c3", "Weekend trip to Hakone", 8, working = true),
                chat("c4", "Settings redesign review", 160),
            ),
            emptyList(),
        )
        rule.setContent {
            CompositionLocalProvider(LocalDark provides false, LocalApp provides app) { ProvideGlass { ThreadsView(app) } }
        }
        rule.waitUntil(20_000) { shows("Fix the iOS archive on CI") }
        shot("chats-start")
        val was = shows("Flaky UI tests on the Mac mini")
        fun toggle() = rule.onNode(SemanticsMatcher("the Lead's fold button") { n ->
            n.config.getOrNull(SemanticsActions.OnClick)?.label in listOf("Show its threads", "Hide its threads")
        })
        val seat = toggle().fetchSemanticsNode().boundsInRoot
        val width = rule.onRoot().fetchSemanticsNode().boundsInRoot.width
        assertTrue("nothing stands after the fold button (${seat.right} of $width)", seat.right < width - 34 * rule.density.density)
        toggle().performClick()
        rule.waitForIdle()
        assertNotEquals("the button didn't fold", was, shows("Flaky UI tests on the Mac mini"))
        shot("chats-flipped")
    }
}
