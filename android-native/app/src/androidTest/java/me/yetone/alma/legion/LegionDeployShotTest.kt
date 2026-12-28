package me.yetone.alma.legion

import android.graphics.Bitmap
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performTextInput
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import me.yetone.alma.agents.LegionDeploySheet
import me.yetone.alma.app.AppModel
import me.yetone.alma.app.LocalApp
import me.yetone.alma.design.LocalDark
import me.yetone.alma.design.Theme
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.networking.LegionApi
import me.yetone.alma.networking.LegionSquadRow
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import java.io.File

/** Sending a squad off: a box with room for a real task, and a task not
 *  sent yet still there when the sheet opens again. */
@RunWith(AndroidJUnit4::class)
class LegionDeployShotTest {
    @get:Rule val rule = createComposeRule()

    @Before fun clean() = LegionDraft.keep("", "sq-shot")
    @After fun leave() = LegionDraft.keep("", "sq-shot")

    private class Fake : Backend {
        @Volatile var fails = true
        override val displayName = "test"
        override val isEncrypted = false
        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse {
            check(path == "/api/legion/deploy") { path }
            if (fails) return HttpResponse(400, mapOf("content-type" to "application/json"), """{"error":"The squad is busy"}""".toByteArray())
            return HttpResponse(200, mapOf("content-type" to "application/json"), """{"lead":"alma:t-1","op":{"id":"op-1"}}""".toByteArray())
        }
        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?) = throw IllegalStateException("offline")
        override suspend fun socket(path: String): BackendSocket = throw IllegalStateException("offline")
        override suspend fun shutdown() {}
    }

    private fun shot(name: String) {
        rule.waitForIdle()
        Thread.sleep(900)
        val dir = InstrumentationRegistry.getInstrumentation().targetContext.getExternalFilesDir("lt-shots")!!
        val bmp = InstrumentationRegistry.getInstrumentation().uiAutomation.takeScreenshot()
        File(dir, "$name.png").outputStream().use { bmp.compress(Bitmap.CompressFormat.PNG, 100, it) }
    }

    @Test fun aTaskNotSentIsKept() {
        val fake = Fake()
        val app = AppModel()
        var open by mutableStateOf(true)
        var dark by mutableStateOf(false)
        var started: String? = null
        rule.setContent {
            CompositionLocalProvider(LocalDark provides dark, LocalApp provides app) {
                Box(Modifier.fillMaxSize().background(Theme.Surface.background)) {
                    if (open) LegionDeploySheet({ LegionApi(fake) }, SQUAD, onDismiss = { open = false }) { lead, _ -> started = lead; open = false }
                }
            }
        }
        fun box() = rule.onNodeWithTag("legionDeployTask", useUnmergedTree = true).fetchSemanticsNode()
        fun typed() = box().config[SemanticsProperties.EditableText].text
        fun waitBox(there: Boolean) = rule.waitUntil(5_000) {
            rule.onAllNodesWithTag("legionDeployTask", useUnmergedTree = true).fetchSemanticsNodes().isNotEmpty() == there
        }
        waitBox(true)
        shot("legion-deploy-empty")
        // Room for eight lines before anything is typed.
        assertTrue("box ${box().size.height}px", box().size.height >= 8 * 18 * rule.density.density)

        rule.onNodeWithTag("legionDeployTask", useUnmergedTree = true).performTextInput(TASK)
        shot("legion-deploy-typed")
        rule.runOnIdle { open = false }
        waitBox(false)
        rule.runOnIdle { dark = true; open = true }
        waitBox(true)
        assertEquals(TASK, typed())
        // Goes on where it was left: the caret is at the end.
        assertEquals(TASK.length, box().config[SemanticsProperties.TextSelectionRange].start)
        shot("legion-deploy-back-dark")
        rule.runOnIdle { dark = false }

        // One that didn't go keeps the task, one that did leaves an empty box.
        rule.onNodeWithText(LegionL.go).performClick()
        rule.waitForIdle()
        Thread.sleep(500)
        assertEquals(TASK, typed())
        assertEquals(TASK, LegionDraft.text(SQUAD.id))
        shot("legion-deploy-failed")
        fake.fails = false
        rule.onNodeWithText(LegionL.go).performClick()
        rule.waitUntil(5_000) { started != null }
        assertEquals("alma:t-1", started)
        assertEquals("", LegionDraft.text(SQUAD.id))
    }

    private companion object {
        val SQUAD = LegionSquadRow(id = "sq-shot", name = "Payments", cwd = "/x/ledger", members = 3, activeLead = null, activeOp = null)
        val TASK = List(6) { "Step ${it + 1}: move one payment path onto the new ledger and add tests." }.joinToString("\n")
    }
}
