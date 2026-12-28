package me.yetone.alma.agents

import androidx.activity.ComponentActivity
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.width
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.getUnclippedBoundsInRoot
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performScrollToIndex
import androidx.compose.ui.unit.dp
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test

/** The change an agent asks to make, on its approval card (postmortem/559). */
class EditPreviewTest {
    @get:Rule val rule = createAndroidComposeRule<ComponentActivity>()

    private fun tool(name: String, input: Map<String, JsonValue>) =
        HerdrToolCall("t1", name, null, input + ("file_path" to JsonValue.Str("/Users/me/alma/Rows.swift")), null, emptyList(), isError = false, done = false)

    private fun show(tool: HerdrToolCall) = rule.setContent {
        Box(Modifier.width(340.dp).testTag("card")) { EditPreview(tool) }
    }

    private fun texts() = rule.onAllNodes(hasText("line", substring = true)).fetchSemanticsNodes().size
    private val list = SemanticsMatcher.keyIsDefined(SemanticsActions.ScrollToIndex)

    /** Each line was a text of its own, all of them made as the card came up. */
    @Test fun aLongFileMakesOnlyTheLinesNearTheCard() {
        show(tool("Write", mapOf("content" to JsonValue.Str((1..2_000).joinToString("\n") { "line $it" }))))
        assertTrue("${texts()} texts", texts() in 2..6)
        rule.onNode(hasText("+line 1\n", substring = true)).assertIsDisplayed()
        rule.onNode(list).performScrollToIndex(249)
        rule.onNode(hasText("+line 2000", substring = true)).assertIsDisplayed()
        assertTrue("${texts()} texts", texts() in 2..6)
        val height = rule.onNodeWithTag("card").getUnclippedBoundsInRoot().run { bottom - top }
        assertTrue("$height", height > 170.dp && height < 210.dp)
    }

    /** A short one is as high as its lines. */
    @Test fun aShortChangeIsAsHighAsItsLines() {
        show(tool("Edit", mapOf("old_string" to JsonValue.Str("line a\nline b"), "new_string" to JsonValue.Str("line a\nline c\nline d"))))
        assertEquals(3, texts())
        val box = rule.onNode(list).getUnclippedBoundsInRoot().run { bottom - top }
        assertTrue("$box", box > 60.dp && box < 90.dp)
    }

    @Test fun severalEditsShowOneAfterAnother() {
        fun edit(a: String, b: String) = JsonValue.of("old_string" to a, "new_string" to b)
        show(tool("MultiEdit", mapOf("edits" to JsonValue.wrap(listOf(edit("line a", "line b"), edit("line c", "line d"))))))
        val tops = listOf("-line a", "+line b", "-line c", "+line d").map { rule.onNode(hasText(it)).getUnclippedBoundsInRoot().top }
        assertEquals(tops.sorted(), tops)
        // Two boxes with room between them.
        assertTrue(tops[2] - tops[1] > (tops[1] - tops[0]) + 10.dp)
    }
}
