package me.yetone.alma.legion

import android.graphics.Bitmap
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.background
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performTextInput
import androidx.compose.ui.unit.dp
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import me.yetone.alma.app.AppModel
import me.yetone.alma.app.LocalApp
import me.yetone.alma.design.LocalDark
import me.yetone.alma.design.Theme
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.networking.LegionApi
import me.yetone.alma.networking.LegionJson
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import java.io.File
import java.util.concurrent.CopyOnWriteArrayList

/** A squad's questions: first in the sheet, answered there in any words;
 *  only an agent's own question sends to its conversation. */
@RunWith(AndroidJUnit4::class)
class LegionAskShotTest {
    @get:Rule val rule = createComposeRule()

    private val asks = listOf(
        """{"id":"a1","from":"grey-heron","text":"Refunds still read the old table. Move them in this round too?","options":["Yes","Next round"],"at":1}""",
        """{"id":"a2","from":"lead","text":"Which database should the new ledger use?","options":[],"at":2}""",
        """{"id":"a3","from":"quiet-fox","text":"Run go test ./...?","options":[],"auto":true,"at":3}""",
    )

    private fun op(phase: String, open: List<Int>) = """
      {"op":{"id":"op","squadId":"s","task":"Move payments onto the new ledger, with tests","lead":"alma:t-cmd","state":"active","phase":"$phase","round":2,"cost":1.24,
        "rounds":[{"title":"Groundwork","tasks":[{"callsign":"grey-heron","what":"Ledger schema and migration"}]}],
        "members":[
          {"callsign":"grey-heron","unitId":"u1","role":"eng","agent":"codex","state":"working","segments":[],"cost":0.47,"ref":"alma:t-1"},
          {"callsign":"quiet-fox","unitId":"u2","role":"rev","agent":"claude","model":"sonnet","state":"needs_you","segments":[],"cost":0.25,"ref":"alma:t-2"}],
        "asks":[${open.joinToString(",") { asks[it] }}],
        "board":{"regions":[{"dir":"server","kind":"dir","churn":4,"cells":[{"q":0,"r":0},{"q":1,"r":0},{"q":0,"r":1}],"scouted":true,"owner":"grey-heron","state":"taken","progress":1}]}},
       "squad":{"id":"s","name":"Payments","formation":"relay","cwd":"/x","orders":{"budget":20}},"progress":{"grey-heron":0.4}}
    """

    private inner class Fake : Backend {
        val sent = CopyOnWriteArrayList<JsonValue>()
        val left = CopyOnWriteArrayList(listOf(0, 1, 2))
        override val displayName = "test"
        override val isEncrypted = false
        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse {
            check(path == "/api/legion/answer") { path }
            val j = JsonValue.parse(String(body!!))!!
            sent += j
            left.removeIf { asks[it].contains("\"id\":\"${j["ask"]?.string}\"") }
            return HttpResponse(200, mapOf("content-type" to "application/json"), op("battle", left).toByteArray())
        }
        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?) = throw IllegalStateException("offline")
        override suspend fun socket(path: String): BackendSocket = throw IllegalStateException("offline")
        override suspend fun shutdown() {}
    }

    private fun shot(name: String) {
        rule.waitForIdle()
        val dir = InstrumentationRegistry.getInstrumentation().targetContext.getExternalFilesDir("lt-shots")!!
        val bmp = InstrumentationRegistry.getInstrumentation().uiAutomation.takeScreenshot()
        File(dir, "$name.png").outputStream().use { bmp.compress(Bitmap.CompressFormat.PNG, 100, it) }
    }

    @Test fun answeredInTheSheet() {
        val fake = Fake()
        val model = LegionModel("alma:t-cmd")
        val app = AppModel()
        var dark by mutableStateOf(false)
        var opened: String? = null
        model.apply(LegionJson.view(JsonValue.parse(op("battle", listOf(0, 1, 2)))))
        rule.setContent {
            CompositionLocalProvider(LocalDark provides dark, LocalApp provides app) {
                Box(Modifier.fillMaxSize().background(Theme.Surface.background).statusBarsPadding().padding(top = 8.dp)) {
                    LegionSheet(model, LegionApi(fake), onOpen = { opened = it.threadId })
                }
            }
        }
        fun top(text: String) = rule.onNodeWithText(text, useUnmergedTree = true).fetchSemanticsNode().boundsInRoot.top
        fun shows(text: String) = rule.onAllNodesWithText(text, substring = true, useUnmergedTree = true).fetchSemanticsNodes().isNotEmpty()
        shot("legion-asks-light")
        rule.runOnIdle { dark = true }
        shot("legion-asks-dark")
        rule.runOnIdle { dark = false }
        // Every question, the reviewer's approval too, before the members.
        assertTrue(top("Run go test ./...?") < top(LegionL.role("rev")))
        assertEquals(1, rule.onAllNodesWithTag("legionAskOwn").fetchSemanticsNodes().size)

        // Typed and sent: gone.
        rule.onNodeWithTag("legionAskOwn").performTextInput("SQLite, one file")
        shot("legion-asks-typed")
        rule.onNodeWithTag("legionAskSend").performClick()
        rule.waitUntil(5_000) { !shows("Which database") }
        assertEquals("a2", fake.sent[0]["ask"]?.string)
        assertEquals("SQLite, one file", fake.sent[0]["answer"]?.string)

        // Options, and one's own words on request; then closed instead.
        rule.onNodeWithText(LegionL.other).performClick()
        rule.waitUntil(5_000) { rule.onAllNodesWithTag("legionAskOwn").fetchSemanticsNodes().isNotEmpty() }
        assertTrue(!shows(LegionL.other))
        shot("legion-asks-other")
        rule.onNodeWithTag("legionAskClose").performClick()
        rule.waitUntil(5_000) { !shows("Refunds still") }
        assertEquals(true, fake.sent[1]["dismiss"]?.bool)
        assertEquals(null, fake.sent[1]["answer"])

        // The approval is given in the reviewer's conversation.
        rule.onNodeWithText(LegionL.openConversation).performClick()
        rule.waitForIdle()
        assertEquals("t-2", opened)

        // The plan waits for its Go: said in words.
        rule.runOnIdle { model.apply(LegionJson.view(JsonValue.parse(op("briefing", emptyList())))) }
        rule.waitUntil(5_000) { shows(LegionL.toConfirm) }
        shot("legion-to-confirm")
    }
}
