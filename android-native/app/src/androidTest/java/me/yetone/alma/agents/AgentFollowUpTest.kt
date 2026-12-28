package me.yetone.alma.agents

import android.content.res.Configuration
import androidx.activity.compose.setContent
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.focus.FocusManager
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.semantics.getOrNull
import androidx.compose.ui.test.ExperimentalTestApi
import androidx.compose.ui.test.hasContentDescription
import androidx.compose.ui.test.hasSetTextAction
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.junit4.createEmptyComposeRule
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performTextInput
import androidx.compose.ui.test.performTextInputSelection
import androidx.compose.ui.text.TextRange
import androidx.core.view.ViewCompat
import androidx.core.view.WindowCompat
import androidx.core.view.WindowInsetsCompat
import androidx.test.core.app.ActivityScenario
import androidx.test.ext.junit.runners.AndroidJUnit4
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import me.yetone.alma.app.AlmaActivity
import me.yetone.alma.app.AppModel
import me.yetone.alma.app.LocalApp
import me.yetone.alma.chat.PromptInfo
import me.yetone.alma.design.LocalNav
import me.yetone.alma.design.NavPath
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith

/** A saved prompt picked in a new chat's page while the chat is being made:
 *  the chat that takes the page's place goes on with it. Mirrors the
 *  follow-up tests of iOS's FirstMessageMotionTests. */
@RunWith(AndroidJUnit4::class)
class AgentFollowUpTest {
    @get:Rule val rule = createEmptyComposeRule()

    private fun field() = rule.onNode(hasSetTextAction())
    private fun <T> has(key: androidx.compose.ui.semantics.SemanticsPropertyKey<T>): T? = field().fetchSemanticsNode().config.getOrNull(key)
    private fun text() = has(SemanticsProperties.EditableText)?.text
    private fun selection() = has(SemanticsProperties.TextSelectionRange)
    private fun shown(what: String) = rule.onAllNodes(hasText(what, substring = true), useUnmergedTree = true).fetchSemanticsNodes().isNotEmpty()

    private lateinit var activity: ActivityScenario<AlmaActivity>

    private fun keyboardUp(): Boolean {
        var up = false
        activity.onActivity { up = ViewCompat.getRootWindowInsets(it.window.decorView)?.isVisible(WindowInsetsCompat.Type.ime()) == true }
        return up
    }

    private fun putKeyboardAway() {
        activity.onActivity { WindowCompat.getInsetsController(it.window, it.window.decorView).hide(WindowInsetsCompat.Type.ime()) }
        rule.waitUntil(5_000) { !keyboardUp() }
        // Its way down.
        Thread.sleep(600)
    }

    private lateinit var focus: FocusManager

    /** [before] runs with the prompt's blank selected in the new chat's page,
     *  [check] in the chat that took its place. [phone]: without the hardware
     *  keyboard the emulator has. */
    private fun followUp(pane: String, phone: Boolean = true, before: () -> Unit = {}, check: () -> Unit) {
        val mac = AgentUnsentTest.Mac(pane)
        val app = AppModel()
        app.useBackendForTesting(mac, asBackend = true)
        val agents = AgentsModel(mac, CoroutineScope(SupervisorJob() + Dispatchers.Main))
        app.useAgentsForTesting(agents)
        agents.start()
        val made = CompletableDeferred<CreatedTab?>()
        val nav = NavPath(listOf(AgentRoute.HOME))
        val t = PendingTabs.begin(
            "alma", "", nav, agentName = "Claude", lazy = true, worktree = false, agent = AgentKind.Claude,
            onFollowUpDraft = { id, draft, blank -> app.agentFleet()!!.saveDraft(draft, id, blank) },
            loadPrompts = { listOf(PromptInfo("1", "Fixing", "  😀 fix {{file}} on {{branch}}  ")) },
        ) { _, _, _ -> made.await() }
        nav.push(t.route)
        try {
            ActivityScenario.launch(AlmaActivity::class.java).use { scenario ->
                activity = scenario
                scenario.onActivity { a ->
                    a.setContent {
                        focus = LocalFocusManager.current
                        val keys = Configuration(LocalConfiguration.current)
                        if (phone) keys.keyboard = Configuration.KEYBOARD_NOKEYS
                        CompositionLocalProvider(LocalApp provides app, LocalNav provides nav, LocalConfiguration provides keys) {
                            val page = nav.ids.last()
                            if (page == t.route) AgentPendingTabView(page) else AgentPaneView(page.removePrefix(AgentRoute.PANE_PREFIX))
                        }
                    }
                }
                rule.waitUntil(15_000) { rule.onAllNodes(hasSetTextAction()).fetchSemanticsNodes().isNotEmpty() }
                field().performTextInput("First")
                rule.onNode(hasContentDescription("Send")).performClick()
                rule.waitUntil(5_000) { t.busy && text().isNullOrEmpty() }
                field().performTextInput("/fix")
                rule.waitUntil(5_000) { shown("Fixing") }
                rule.onNode(hasText("Fixing"), useUnmergedTree = true).performClick()
                rule.waitUntil(5_000) { selection() == TextRange(9, 17) && keyboardUp() }
                before()
                rule.waitForIdle()
                made.complete(CreatedTab(pane))
                rule.waitUntil(15_000) { nav.ids.last() == AgentRoute.pane(pane) && shown("Look over the release notes.") }
                rule.waitUntil(5_000) { !text().isNullOrEmpty() }
                rule.waitForIdle()
                check()
            }
        } finally {
            agents.stop()
            PendingTabs.clear()
            AgentComposerDrafts.save(null, pane, "", emptyList())
        }
    }

    private fun typingFillsTheBlank() {
        rule.waitUntil(5_000) { has(SemanticsProperties.Focused) == true }
        field().performTextInput("a.kt")
        rule.waitForIdle()
        assertEquals("😀 fix a.kt on {{branch}}", text())
    }

    @Test fun typingInTheNewChatFillsTheSelectedBlank() = followUp("follow1") { typingFillsTheBlank() }

    @Test fun soDoesAHardwareKeyboard() = followUp("follow4", phone = false, before = ::putKeyboardAway) { typingFillsTheBlank() }

    @Test fun aKeyboardPutAwayStaysAway() = followUp("follow5", before = ::putKeyboardAway) {
        Thread.sleep(600)
        assertEquals("😀 fix {{file}} on {{branch}}", text())
        assertEquals(false, keyboardUp())
    }

    @Test fun aFieldTheCursorLeftIsNotTakenBack() = followUp("follow6", phone = false, before = { rule.runOnIdle { focus.clearFocus() } }) {
        Thread.sleep(600)
        assertEquals("😀 fix {{file}} on {{branch}}", text())
        assertEquals(false, has(SemanticsProperties.Focused))
    }

    @OptIn(ExperimentalTestApi::class)
    @Test fun aBlankTheCaretLeftStaysUnselected() = followUp("follow2", before = { field().performTextInputSelection(TextRange.Zero) }) {
        assertEquals("😀 fix {{file}} on {{branch}}", text())
        assertEquals(true, selection()?.collapsed)
    }

    @Test fun aNewerDraftInTheChatStays() = followUp("follow3", before = { AgentComposerDrafts.saveText(null, "follow3", "newer {{file}}") }) {
        assertEquals("newer {{file}}", text())
        assertEquals(true, selection()?.collapsed)
        assertEquals("newer {{file}}", AgentComposerDrafts.load(null, "follow3").first)
    }
}
