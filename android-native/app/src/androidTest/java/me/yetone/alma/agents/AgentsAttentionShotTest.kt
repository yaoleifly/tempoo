package me.yetone.alma.agents

import android.graphics.Bitmap
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.platform.LocalUriHandler
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.longClick
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performTouchInput
import androidx.compose.ui.unit.DpOffset
import androidx.compose.ui.unit.dp
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import kotlinx.coroutines.channels.ReceiveChannel
import me.yetone.alma.design.AlertButton
import me.yetone.alma.design.IosConfirmationDialog
import me.yetone.alma.design.IosMenu
import me.yetone.alma.design.LocalDark
import me.yetone.alma.design.MenuItem
import me.yetone.alma.design.SwipeAction
import me.yetone.alma.design.Sys
import me.yetone.alma.design.Theme
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.support.JsonValue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import java.io.File
import java.time.LocalTime
import java.time.ZoneId

/** The Agents list's attention rows: what Needs You waits for, the Later
 *  section and its times, the PR badges and their menu, and Amp in the
 *  new-tab menu, to look at by eye. */
@RunWith(AndroidJUnit4::class)
class AgentsAttentionShotTest {
    @get:Rule val rule = createComposeRule()

    private object NoBackend : Backend {
        override val displayName = "test"
        override val isEncrypted = false
        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse = throw IllegalStateException("offline")
        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?) = throw IllegalStateException("offline")
        override suspend fun socket(path: String): BackendSocket = throw IllegalStateException("offline")
        override suspend fun shutdown() {}
    }

    private fun tab(id: String, label: String, status: String) =
        JsonValue.of("tab_id" to id, "workspace_id" to "w1", "label" to label, "agent_status" to status)

    private fun pane(id: String, tab: String, agent: String?, status: String, vararg more: Pair<String, Any?>) = JsonValue.of(
        "pane_id" to id, "workspace_id" to "w1", "tab_id" to tab, "agent" to agent, "agent_status" to status,
        "cwd" to "/Users/me/alma", *more,
    )

    private val snapshot = HerdrSnapshot.from(
        JsonValue.of(
            "workspaces" to JsonValue.Arr(listOf(JsonValue.of("workspace_id" to "w1", "label" to "alma"))),
            "tabs" to JsonValue.Arr(
                listOf(
                    tab("t1", "Release notes", "blocked"),
                    tab("t2", "Thread search", "blocked"),
                    tab("t3", "Flaky relay test", "idle"),
                    tab("t4", "Android Later", "working"),
                    tab("t5", "Fix the PR badge", "done"),
                    tab("t6", "Settings polish", "idle"),
                    tab("t7", "Old migration", "idle"),
                ),
            ),
            "panes" to JsonValue.Arr(
                listOf(
                    pane("a", "t1", "claude", "blocked", "blocked_kind" to "approve", "turn_title" to "Tag v0.4.1043"),
                    pane("b", "t2", "codex", "blocked", "blocked_kind" to "ask", "turn_title" to "Which index?"),
                    pane("c", "t3", null, "unknown", "agent_exited" to JsonValue.of("agent" to "claude", "at" to 1_700_000_000_000L)),
                    pane("d", "t4", "amp", "working", "turn_title" to "Port LaterChoice"),
                    pane("e", "t5", "claude", "done", "turn_title" to "Lavender for merged"),
                    pane("f", "t6", "claude", "idle"),
                    pane("g", "t7", "codex", "idle"),
                ),
            ),
        ),
    )

    private fun pr(n: Int, state: String, checks: String?) = HerdrPR.from(
        JsonValue.of(
            "number" to n, "url" to "https://github.com/yetone/alma/pull/$n", "title" to "Agents list: Later and Handled",
            "state" to state, "branch" to "and-agents", "base" to "main", "checks" to checks, "mergeable" to "MERGEABLE",
        ),
    )!!

    private val prs = mapOf(
        "t4" to pr(1287, "OPEN", "success"),
        "t5" to pr(1291, "OPEN", "failure"),
        "t6" to pr(1264, "MERGED", null),
    )

    private val tomorrow = java.time.ZonedDateTime.now().plusDays(1).with(LocalTime.of(9, 0)).toInstant()

    @Test fun attention() {
        var dark by mutableStateOf(false)
        var later by mutableStateOf(false)
        var newTab by mutableStateOf(false)
        var round by mutableStateOf(0)
        // The working row's indicator never stops: drive the clock by hand.
        rule.mainClock.autoAdvance = false
        rule.setContent {
            CompositionLocalProvider(LocalDark provides dark) {
                val scope = rememberCoroutineScope()
                val uri = LocalUriHandler.current
                val agents = androidx.compose.runtime.remember { AgentsModel(NoBackend, scope) }
                val pane = snapshot.pane("e")!!
                key(round) {
                    Box(Modifier.fillMaxSize().background(Theme.Surface.background)) {
                        Column(Modifier.fillMaxWidth().statusBarsPadding().padding(top = 44.dp)) {
                            FoldHeader("Needs You", 3, false) {}
                            for ((i, id) in listOf("t1", "t2", "t3").withIndex()) {
                                val t = snapshot.tab(id)!!
                                val note = when (id) { "t1" -> RowNote.Approval; "t2" -> RowNote.Answer; else -> RowNote.Exited }
                                TabListRow(
                                    t, snapshot, muted = false, read = false, note = note, pr = null,
                                    open = {}, rename = {}, close = {}, mute = null, pin = null,
                                    leading = listOf(SwipeAction("Handled", "checkmark", Sys.green) {}, SwipeAction("Later", "clock", Sys.indigo) {}),
                                    prItems = emptyList(),
                                )
                            }
                            FoldHeader("Working", 3, false) {}
                            for ((i, id) in listOf("t4", "t5", "t6").withIndex()) {
                                val t = snapshot.tab(id)!!
                                val p = prs[id]
                                val items = if (id == "t5") prMenuItems(PRTarget(p!!, pane), agents, scope, uri) {} else emptyList()
                                Box(Modifier.testTag("row-$id")) {
                                    TabListRow(
                                        t, snapshot, muted = false, read = false, note = null, pr = p,
                                        open = {}, rename = {}, close = {}, mute = null, pin = null,
                                        leading = emptyList(), prItems = items,
                                    )
                                }
                            }
                            FoldHeader("Later", 1, false) {}
                            Box(Modifier.graphicsLayer { alpha = 0.55f }) {
                                TabListRow(
                                    snapshot.tab("t7")!!, snapshot, muted = false, read = false,
                                    note = RowNote.Later(tomorrow), pr = null,
                                    open = {}, rename = {}, close = {}, mute = null, pin = null,
                                    leading = listOf(SwipeAction("Back to List", "arrow.uturn.backward", Sys.indigo) {}),
                                    prItems = emptyList(),
                                )
                            }
                            Spacer(Modifier.height(24.dp))
                            UndoToast("Moved to Later · " + LaterChoice.`when`(tomorrow), Modifier.align(Alignment.CenterHorizontally)) {}
                        }
                        Box(Modifier.align(Alignment.TopEnd).statusBarsPadding().padding(end = 8.dp).height(44.dp)) {
                            IosMenu(
                                newTab, { newTab = false },
                                listOf(MenuItem.Header("New Tab in alma")) +
                                    AgentKind.entries.map { agent -> MenuItem(agent.title, icon = { AgentMenuMark(agent) }) {} },
                                offset = DpOffset(0.dp, (-1).dp),
                                alignment = Alignment.TopEnd,
                            )
                        }
                        if (later) {
                            IosConfirmationDialog(
                                "", null,
                                LaterChoice.all(java.time.Instant.now()).map { AlertButton(it.title) {} } +
                                    AlertButton("Cancel", AlertButton.Role.Cancel),
                                onDismiss = { later = false },
                            )
                        }
                    }
                }
            }
        }
        val dir = InstrumentationRegistry.getInstrumentation().targetContext.getExternalFilesDir("attention-shots")!!
        fun save(name: String) {
            // Twice: a dialog or popup window composes on the frame after it
            // opens, and its enter animation needs the clock after that.
            repeat(2) {
                rule.mainClock.advanceTimeBy(900)
                rule.waitForIdle()
                Thread.sleep(300)
            }
            val bmp = InstrumentationRegistry.getInstrumentation().uiAutomation.takeScreenshot()
            File(dir, "$name.png").outputStream().use { bmp.compress(Bitmap.CompressFormat.PNG, 100, it) }
        }
        for (scheme in listOf("light", "dark")) {
            dark = scheme == "dark"
            later = false
            newTab = false
            round++
            save("attention-1-list-$scheme")
            later = true
            save("attention-2-later-$scheme")
            later = false
            rule.mainClock.advanceTimeBy(600)
            rule.onNodeWithTag("row-t5").performTouchInput { longClick() }
            save("attention-3-pr-menu-$scheme")
            round++
            rule.mainClock.advanceTimeBy(600)
            newTab = true
            save("attention-4-new-tab-$scheme")
            newTab = false
        }
    }
}
