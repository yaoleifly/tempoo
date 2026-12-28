package me.yetone.alma.agents

import androidx.activity.ComponentActivity
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.mutableStateOf
import androidx.compose.ui.Modifier
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.hasClickAction
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.onRoot
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performTouchInput
import androidx.compose.ui.test.swipeUp
import androidx.compose.ui.unit.dp
import androidx.test.ext.junit.runners.AndroidJUnit4
import me.yetone.alma.chat.PromptInfo
import me.yetone.alma.chat.SkillInfo
import me.yetone.alma.chat.SlashMenu
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith

/** The lists over the field after "/": only the rows in sight are made, and
 *  what was typed keeps its best match on top (postmortem/571). */
@RunWith(AndroidJUnit4::class)
class SlashListTest {
    @get:Rule val rule = createAndroidComposeRule<ComponentActivity>()
    private val verbs = listOf("commit", "review", "deploy", "test", "zeta")
    private val all = (0 until 136).map { AgentCommand("${verbs[it % 5]}-$it", "What $it does") }

    private fun rows() = rule.onAllNodes(hasClickAction()).fetchSemanticsNodes().size

    @Test fun onlyRowsInSightAreMade() {
        val typed = mutableStateOf("")
        var picked = ""
        rule.setContent { Box(Modifier.fillMaxSize()) { SlashCommandList(AgentCommand.matching(typed.value, all)) { picked = it.name } } }
        assertTrue("made ${rows()}", rows() in 5..14)
        rule.onNodeWithText("/commit-0", useUnmergedTree = true).assertIsDisplayed()
        // "zeta" moves what was first far down the list: the list stays at its top.
        typed.value = "z"
        rule.waitForIdle()
        rule.onNodeWithText("/zeta-4", useUnmergedTree = true).assertIsDisplayed()
        typed.value = "t"
        rule.waitForIdle()
        rule.onNodeWithText("/test-3", useUnmergedTree = true).assertIsDisplayed().performClick()
        assertEquals("test-3", picked)
        typed.value = "zeta-134"
        rule.waitForIdle()
        assertEquals(1, rows())
        assertTrue("one row makes a one-row list", rule.onRoot().fetchSemanticsNode().children.first().boundsInRoot.height < with(rule.density) { 80.dp.toPx() })
    }

    /** The computer's prompts are read after the commands show. */
    @Test fun promptsLeadTheCommands() {
        val prompts = mutableStateOf(emptyList<PromptInfo>())
        var picked = ""
        rule.setContent { Box(Modifier.fillMaxSize()) { SlashCommandList(all, prompts = prompts.value, pickPrompt = { picked = it.name }) {} } }
        rule.onNodeWithText("COMMANDS", useUnmergedTree = true).assertDoesNotExist()
        prompts.value = listOf(PromptInfo("p1", "Clean branch", "Clean {{branch}}"))
        rule.waitForIdle()
        fun top(text: String) = rule.onNodeWithText(text, useUnmergedTree = true).assertIsDisplayed().fetchSemanticsNode().boundsInRoot.top
        assertTrue(top("Clean branch") < top("COMMANDS"))
        assertTrue(top("COMMANDS") < top("/commit-0"))
        rule.onNodeWithText("Clean branch", useUnmergedTree = true).performClick()
        assertEquals("Clean branch", picked)
    }

    @Test fun promptsAreListedWithTheCommands() {
        var command = ""
        var prompt = ""
        rule.setContent {
            Box(Modifier.fillMaxSize()) {
                SlashCommandList(all.take(1), prompts = listOf(PromptInfo("p", "Tidy up", "Tidy {{file}}")), pickPrompt = { prompt = it.id }) { command = it.name }
            }
        }
        rule.onNodeWithText("/commit-0", useUnmergedTree = true).assertIsDisplayed()
        rule.onNodeWithText("Tidy up", useUnmergedTree = true).assertIsDisplayed().performClick()
        assertEquals("p", prompt)
        assertEquals("", command)
    }

    @Test fun theChatsMenuToo() {
        val typed = mutableStateOf("")
        val skills = all.map { SkillInfo(it.name, it.name, it.description, true) }
        rule.setContent { Box(Modifier.fillMaxSize()) { SlashMenu(typed.value, skills, emptyList(), emptyList(), emptySet(), true, false, {}, {}, {}, {}, {}) } }
        assertTrue("made ${rows()}", rows() in 5..14)
        rule.onNodeWithText("/compact", useUnmergedTree = true).assertIsDisplayed()
        typed.value = "ze"
        rule.waitForIdle()
        rule.onNodeWithText("zeta-4", useUnmergedTree = true).assertIsDisplayed()
        rule.onNodeWithText("zeta-4", useUnmergedTree = true).performTouchInput { swipeUp(startY = 0f, endY = -400f) }
        rule.waitForIdle()
        assertTrue("made ${rows()}", rows() in 5..16)
        typed.value = "nothing"
        rule.waitForIdle()
        assertEquals(0, rows())
    }
}
