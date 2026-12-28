package me.yetone.alma.agents

import android.graphics.Bitmap
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.performClick
import androidx.compose.ui.unit.dp
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import me.yetone.alma.design.LocalDark
import me.yetone.alma.design.Theme
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import java.io.File

/** Codex's own summary of a compacted context is a line in the chat, and a page when it is tapped (X: elespitter). */
@RunWith(AndroidJUnit4::class)
class AgentCompactionTest {
    @get:Rule val rule = createComposeRule()

    private fun item(id: String, kind: HerdrChatItem.Kind, text: String, summary: String? = null) =
        HerdrChatItem(id, kind, text, emptyList(), null, false, summary = summary)

    private val items = listOf(
        item("u1", HerdrChatItem.Kind.User, "Rename the helper in util.go"),
        item("a1", HerdrChatItem.Kind.Assistant, "Renamed it, and changed its callers."),
        item("c1", HerdrChatItem.Kind.Notice, "Context compacted", "## Handoff summary\n\n" + (1..40).joinToString("\n") { "- Step $it: the helper was renamed." }),
        item("a2", HerdrChatItem.Kind.Assistant, "Now the tests."),
    )

    @Test fun foldedUntilTapped() {
        var dark by mutableStateOf(false)
        rule.setContent {
            CompositionLocalProvider(LocalDark provides dark) {
                Column(
                    Modifier.fillMaxSize().background(Theme.Surface.background).padding(horizontal = 16.dp, vertical = 48.dp),
                    verticalArrangement = Arrangement.spacedBy(14.dp),
                ) { AgentChatGroup.grouping(items).forEach { AgentChatGroupView(it) } }
            }
        }
        val dir = InstrumentationRegistry.getInstrumentation().targetContext.getExternalFilesDir("compaction-shots")!!
        fun save(name: String) {
            rule.waitForIdle()
            Thread.sleep(700)
            val bmp = InstrumentationRegistry.getInstrumentation().uiAutomation.takeScreenshot()
            File(dir, "$name.png").outputStream().use { bmp.compress(Bitmap.CompressFormat.PNG, 100, it) }
        }
        fun summaries() = rule.onAllNodes(hasText("Handoff summary", substring = true), useUnmergedTree = true).fetchSemanticsNodes().size
        save("light")
        assertEquals(0, summaries())
        dark = true
        save("dark")
        val mark = hasText("Context compacted") or hasText("上下文已压缩")
        rule.onAllNodes(mark)[0].performClick()
        save("open-dark")
        assertTrue("the tap opened nothing", summaries() > 0)
    }
}
