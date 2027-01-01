package me.yetone.alma.agents

import android.graphics.Bitmap
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.unit.dp
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.LocalDark
import me.yetone.alma.design.T
import me.yetone.alma.design.Theme
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import java.io.File

/** A chat's goal and loop (AgentGoal.kt): the chip under the title in each
 *  state, the marks on the agents list's rows, the sheet for Claude and for
 *  a paused Codex goal, and the editor. Light and dark. */
@RunWith(AndroidJUnit4::class)
class GoalLoopShotTest {
    @get:Rule val rule = createComposeRule()

    private val min = 60_000L
    private val now = System.currentTimeMillis()

    private val claudeGoal = HerdrGoal(
        objective = "All tests in electron/herdr pass and the PR's CI is green",
        status = "active", since = now - 32 * min, at = now - 3 * min, checks = 3,
        last = HerdrGoalCheck(now - 3 * min, false, "Two tests in herdr-ongoing.test.ts still fail: the cron loop's next run is read from the wrong field, and a cleared goal is still reported as active. CI hasn't run on the latest push yet."),
        earlier = listOf(
            HerdrGoalCheck(now - 14 * min, false, "Five tests failing after the parser change."),
            HerdrGoalCheck(now - 25 * min, false, "The build doesn't compile yet."),
        ),
    )
    private val loop = HerdrLoop("/babysit-prs", every = 1800, next = now + 9 * min, runs = 4, since = now - 90 * min, last = now - 21 * min)
    private val codexGoal = HerdrGoal(
        objective = "Migrate the settings store to SQLite without losing anyone's data",
        status = "budget_limited", since = now - 75 * min, at = now - 2 * min,
        tokenBudget = 500_000, tokensUsed = 500_000, timeUsedSeconds = 72 * 60,
    )

    private fun tab(id: String, label: String) =
        JsonValue.of("tab_id" to id, "workspace_id" to "w1", "label" to label, "agent_status" to "idle")

    private fun pane(id: String, tab: String, agent: String) = JsonValue.of(
        "pane_id" to id, "workspace_id" to "w1", "tab_id" to tab, "agent" to agent, "agent_status" to "idle",
        "cwd" to "/Users/me/alma", "turn_title" to "Herdr goal and loop",
    )

    private val snapshot = HerdrSnapshot.from(
        JsonValue.of(
            "workspaces" to JsonValue.Arr(listOf(JsonValue.of("workspace_id" to "w1", "label" to "alma"))),
            "tabs" to JsonValue.Arr(listOf(tab("t1", "Fix herdr tests"), tab("t2", "Babysit PRs"), tab("t3", "Settings migration"))),
            "panes" to JsonValue.Arr(listOf(pane("a", "t1", "claude"), pane("b", "t2", "claude"), pane("c", "t3", "codex"))),
        ),
    )
    private val rows = mapOf(
        "t1" to HerdrGoalLoop(claudeGoal),
        "t2" to HerdrGoalLoop(loop = loop),
        "t3" to HerdrGoalLoop(codexGoal),
    )

    private val dir get() = InstrumentationRegistry.getInstrumentation().targetContext.getExternalFilesDir("goal-shots")!!

    private fun shoot(name: String) {
        rule.waitForIdle()
        Thread.sleep(700)
        val bmp = InstrumentationRegistry.getInstrumentation().uiAutomation.takeScreenshot()
        File(dir, "$name.png").outputStream().use { bmp.compress(Bitmap.CompressFormat.PNG, 100, it) }
    }

    @Test fun chipsAndRows() {
        var dark by mutableStateOf(false)
        rule.setContent {
            CompositionLocalProvider(LocalDark provides dark) {
                Column(Modifier.fillMaxSize().background(Theme.Surface.background).statusBarsPadding().padding(top = 24.dp)) {
                    Column(Modifier.fillMaxWidth(), horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(10.dp)) {
                        GoalLoopChip(HerdrGoalLoop(claudeGoal)) {}
                        GoalLoopChip(HerdrGoalLoop(claudeGoal, loop)) {}
                        GoalLoopChip(HerdrGoalLoop(claudeGoal.copy(status = "met", at = now))) {}
                        GoalLoopChip(HerdrGoalLoop(codexGoal)) {}
                        GoalLoopChip(HerdrGoalLoop(codexGoal.copy(status = "paused"))) {}
                        GoalLoopChip(HerdrGoalLoop(loop = loop)) {}
                        GoalLoopChip(HerdrGoalLoop(loop = loop.copy(next = null))) {}
                    }
                    Spacer(Modifier.height(24.dp))
                    for ((i, id) in listOf("t1", "t2", "t3").withIndex()) {
                        TabListRow(
                            snapshot.tab(id)!!, snapshot, muted = false, read = true, note = null, pr = null,
                            open = {}, rename = {}, close = {}, mute = null, pin = null,
                            leading = emptyList(), prItems = emptyList(),
                            goalLoop = rows.getValue(id),
                        )
                    }
                }
            }
        }
        for (scheme in listOf("light", "dark")) {
            dark = scheme == "dark"
            shoot("chips-$scheme")
        }
    }

    @Test fun claudeSheet() {
        var dark by mutableStateOf(false)
        val sent = mutableListOf<String>()
        rule.setContent {
            CompositionLocalProvider(LocalDark provides dark) {
                SheetFrame("claude") {
                    GoalLoopSheetBody(HerdrGoalLoop(claudeGoal, loop), "claude", working = false, skew = 0, send = { sent += it }, edit = { _, _ -> })
                }
            }
        }
        for (scheme in listOf("light", "dark")) {
            dark = scheme == "dark"
            shoot("sheet-claude-$scheme")
        }
        rule.onNodeWithText("2 earlier checks").performClick()
        rule.onNodeWithText("Two tests", substring = true).performClick()
        shoot("sheet-claude-open-dark")
        rule.onNodeWithText("Clear goal").performClick()
        rule.onNodeWithText("Run now").performClick()
        rule.onNodeWithText("Stop loop").performClick()
        assertEquals(listOf("/goal clear", "/babysit-prs", GoalLoopCommands.STOP_LOOP), sent)
    }

    @Test fun codexSheetAndEmpty() {
        var dark by mutableStateOf(false)
        val sent = mutableListOf<String>()
        rule.setContent {
            CompositionLocalProvider(LocalDark provides dark) {
                Column(Modifier.fillMaxSize().background(Theme.Surface.grouped)) {
                    SheetFrame("codex", Modifier.weight(1f)) {
                        GoalLoopSheetBody(HerdrGoalLoop(codexGoal.copy(status = "paused")), "codex", working = false, skew = 0, send = { sent += it }, edit = { _, _ -> })
                    }
                    SheetFrame("claude, nothing yet", Modifier.weight(1f)) {
                        GoalLoopSheetBody(null, "claude", working = false, skew = 0, send = { sent += it }, edit = { _, _ -> })
                    }
                }
            }
        }
        for (scheme in listOf("light", "dark")) {
            dark = scheme == "dark"
            shoot("sheet-codex-$scheme")
        }
        rule.onNodeWithText("Resume").performClick()
        assertEquals(listOf("/goal resume"), sent)
    }

    @Test fun editor() {
        var dark by mutableStateOf(false)
        val sent = mutableListOf<String>()
        rule.setContent {
            CompositionLocalProvider(LocalDark provides dark) {
                Box(Modifier.fillMaxSize().background(Theme.Surface.background))
                GoalLoopEditor("claude", GoalEditorMode.Loop, "/babysit-prs", onDismiss = {}) { sent += it }
            }
        }
        for (scheme in listOf("light", "dark")) {
            dark = scheme == "dark"
            shoot("editor-$scheme")
        }
        rule.onNodeWithText("1h").performClick()
        rule.onNodeWithText("Send").performClick()
        assertEquals(listOf("/loop 1h /babysit-prs"), sent)
    }

    /** A sheet's body as the sheet shows it, without the sheet. */
    @androidx.compose.runtime.Composable
    private fun SheetFrame(label: String, modifier: Modifier = Modifier.fillMaxSize(), content: @androidx.compose.runtime.Composable () -> Unit) {
        Column(modifier.fillMaxWidth().background(Theme.Surface.grouped).statusBarsPadding().padding(top = 12.dp)) {
            T(label, IosFont.caption2, Theme.Text.tertiary, Modifier.padding(start = 20.dp))
            Box(Modifier.padding(8.dp).clip(RoundedCornerShape(24.dp)).background(Theme.Surface.grouped)) { content() }
        }
    }
}
