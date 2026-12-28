package me.yetone.alma.chat

import android.graphics.Bitmap
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.unit.dp
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import me.yetone.alma.agents.AgentChatItemView
import me.yetone.alma.agents.HerdrChatItem
import me.yetone.alma.design.LocalDark
import me.yetone.alma.design.Theme
import me.yetone.alma.support.JsonValue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import java.io.File

/** A lead's report and an operation's words, in an agent's chat and in one of
 *  Alma's: a chip each, opened with a tap, to look at by eye. */
@RunWith(AndroidJUnit4::class)
class RelayNoteShotTest {
    @get:Rule val rule = createComposeRule()

    private val two = "<lead-report> 2 threads of yours stopped.\n\n#1 \"Bolt: the battle panel (desktop)\" (Codex on my.local) needs the user (a permission prompt or a question).\nIts last reply:\nThe panel is drawn.\nIt asks the user:\nMay I delete the old one?\n\n#2 \"小明：接口核对\" (Claude Code) finished.\nIts last reply:\n两个接口都对上了，**12 个用例全部通过**。\n\n- `go test ./api` 通过\n- 没有动数据库\nPR #7 open, CI passed (https://github.com/me/app/pull/7).\n\n1 other thread is still working.\nDecide what comes next. </lead-report>"
    private val one = "<lead-report> A thread of yours stopped.\n\n#1 \"小明：接口核对\" (Claude Code) finished.\nIts last reply:\n都对上了。\n\nNo other thread is working.\nDecide what comes next. </lead-report>"
    private val brief = "<legion-op id=\"op_1\">\nYou command the squad \"First Squad\" (formation: line) in /Users/me/app.\n\nTask: tidy the API\n</legion-op>"

    private fun item(id: String, kind: HerdrChatItem.Kind, text: String) = HerdrChatItem(id, kind, text, emptyList(), null, false)
    private fun message(id: String, text: String) = ChatMessage.from(JsonValue.of(
        "id" to id, "threadId" to "t1", "createdAt" to "2026-12-26T08:00:00Z",
        "message" to JsonValue.of("role" to "user", "parts" to listOf(JsonValue.of("type" to "text", "text" to text))),
    ))!!

    @Test fun chips() {
        var dark by mutableStateOf(false)
        var alma by mutableStateOf(false)
        rule.setContent {
            CompositionLocalProvider(LocalDark provides dark) {
                Column(Modifier.fillMaxSize().background(Theme.Surface.background).padding(top = 40.dp), verticalArrangement = Arrangement.spacedBy(14.dp)) {
                    if (alma) {
                        for (m in listOf(message("a", "Tidy the API"), message("b", brief), message("c", two))) MessageRow(m, isLast = false, generating = false)
                    } else {
                        Column(Modifier.padding(horizontal = 16.dp), verticalArrangement = Arrangement.spacedBy(14.dp)) {
                            for (i in listOf(item("1", HerdrChatItem.Kind.User, "把接口核对一遍"), item("2", HerdrChatItem.Kind.User, brief), item("3", HerdrChatItem.Kind.User, one), item("4", HerdrChatItem.Kind.User, two), item("5", HerdrChatItem.Kind.Assistant, "两个线程都有结果了。"))) AgentChatItemView(i)
                        }
                    }
                }
            }
        }
        shot("agent-closed")
        val name = RelayNote.of(two)!!.title
        rule.onNodeWithContentDescription(name).performClick()
        rule.onNodeWithText("Bolt: the battle panel (desktop)").assertExists()
        shot("agent-open")
        dark = true
        shot("agent-open-dark")
        alma = true
        rule.onNodeWithContentDescription(name).performClick()
        shot("alma-open-dark")
        dark = false
        shot("alma-open")
    }

    private fun shot(name: String) {
        rule.mainClock.advanceTimeBy(1000)
        rule.waitForIdle()
        val bmp = InstrumentationRegistry.getInstrumentation().uiAutomation.takeScreenshot()
        val dir = File(InstrumentationRegistry.getInstrumentation().targetContext.getExternalFilesDir(null), "lt-shots").apply { mkdirs() }
        File(dir, "$name.png").outputStream().use { bmp.compress(Bitmap.CompressFormat.PNG, 100, it) }
    }
}
