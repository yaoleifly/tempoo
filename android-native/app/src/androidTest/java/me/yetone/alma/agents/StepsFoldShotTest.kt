package me.yetone.alma.agents

import android.graphics.Bitmap
import androidx.activity.ComponentActivity
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.lazy.items
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.asAndroidBitmap
import androidx.compose.ui.test.captureToImage
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onRoot
import androidx.compose.ui.test.performClick
import androidx.compose.ui.unit.dp
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import kotlinx.coroutines.runBlocking
import me.yetone.alma.app.AlmaApplication
import me.yetone.alma.app.LocalApp
import me.yetone.alma.chat.FoldChange
import me.yetone.alma.chat.ToolExpand
import me.yetone.alma.design.LocalDark
import me.yetone.alma.design.Theme
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.relay.RelayResponseHead
import me.yetone.alma.relay.TunnelBody
import me.yetone.alma.support.JsonValue
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import java.io.File

/** A live run of steps folds to its line and back (X: @elespitter), and
 *  Settings → Tool calls and Fold thinking say how it starts. */
@RunWith(AndroidJUnit4::class)
class StepsFoldShotTest {
    @get:Rule val rule = createAndroidComposeRule<ComponentActivity>()

    /** Merges what is PUT and answers with it, as the computer does. */
    private class Computer : Backend {
        var ui: Map<String, JsonValue> = emptyMap()
        var chat: Map<String, JsonValue> = emptyMap()
        override val displayName = "test"
        override val isEncrypted = false
        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse {
            if (path != "/api/settings") return HttpResponse(404, emptyMap(), ByteArray(0))
            val j = body?.let { JsonValue.parse(it) }
            ui = ui + (j?.get("ui")?.obj ?: emptyMap())
            chat = chat + (j?.get("chat")?.obj ?: emptyMap())
            return HttpResponse(200, emptyMap(), JsonValue.of("ui" to JsonValue.Obj(ui), "chat" to JsonValue.Obj(chat)).encoded())
        }
        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?): Pair<RelayResponseHead, TunnelBody> = error("no")
        override suspend fun socket(path: String): BackendSocket = error("no")
        override suspend fun shutdown() {}
    }

    private val app = AlmaApplication.app
    private var live by mutableStateOf(true)

    @Before fun connect() { rule.runOnUiThread { app.useBackendForTesting(Computer()) } }
    @After fun reset() { set(FoldChange(tools = ToolExpand.Auto)); set(FoldChange(foldThinking = false)) }

    private fun set(c: FoldChange) {
        rule.runOnUiThread { app.setFold(c) }
        rule.waitForIdle()
    }

    private fun tool(i: Int, done: Boolean = true) = HerdrChatItem(
        "t$i", HerdrChatItem.Kind.Tool, null, emptyList(),
        HerdrToolCall("t$i", "Bash", "step $i", mapOf("command" to JsonValue.wrap("go test ./internal/herdr -run Step$i")), "ok  \tserver-go/internal/herdr\t0.$i s\nPASS", emptyList(), false, done),
        false,
    )
    private fun words(id: String, kind: HerdrChatItem.Kind, text: String) = HerdrChatItem(id, kind, text, emptyList(), null, false)

    private fun steps(live: Boolean) = (1..7).map { tool(it) } + tool(8, done = !live) +
        words("k", HerdrChatItem.Kind.Thinking, "The switch goes through the session, so the pane has to be read first.")

    private fun show() {
        rule.setContent {
            CompositionLocalProvider(LocalApp provides app, LocalDark provides false) {
                LazyColumn(
                    Modifier.fillMaxSize().background(Theme.Surface.background), list,
                    contentPadding = PaddingValues(16.dp, 60.dp), verticalArrangement = Arrangement.spacedBy(14.dp),
                ) {
                    val all = listOf(words("u", HerdrChatItem.Kind.User, "Make the model switch work in a running chat.")) + steps(live) +
                        (0..30).map { words(if (it % 2 == 0) "u$it" else "a$it", if (it % 2 == 0) HerdrChatItem.Kind.User else HerdrChatItem.Kind.Assistant, "Message $it, long enough to take some room on the page.") }
                    items(AgentChatGroup.grouping(all), key = { it.id }) { g ->
                        AgentChatGroupView(g, held = live && g.isSteps, liveThought = live && g.isSteps)
                    }
                }
            }
        }
        rule.waitForIdle()
    }
    private val list = LazyListState()

    private fun shown(text: String) = rule.onAllNodesWithText(text, substring = true).fetchSemanticsNodes().size
    private fun steps() = (1..8).filter { rule.onAllNodesWithText("step $it").fetchSemanticsNodes().isNotEmpty() }
    private fun tapLine() {
        // The line is the group's first text: "Ran 7 commands", or its summary once done.
        rule.onAllNodesWithText("7 commands", substring = true).fetchSemanticsNodes().let { n ->
            if (n.isNotEmpty()) rule.onAllNodesWithText("7 commands", substring = true)[0].performClick()
            else rule.onAllNodesWithText("8 commands", substring = true)[0].performClick()
        }
        rule.waitForIdle()
    }

    private fun shot(name: String) {
        rule.waitForIdle()
        Thread.sleep(500)
        val dir = InstrumentationRegistry.getInstrumentation().targetContext.getExternalFilesDir("steps-fold")!!
        val bmp = rule.onRoot().captureToImage().asAndroidBitmap()
        File(dir, "$name.png").outputStream().use { bmp.compress(Bitmap.CompressFormat.PNG, 100, it) }
    }

    @Test fun aLiveRunFoldsToItsLine() {
        show()
        shot("1-live")
        assertEquals("the last few while it runs", listOf(6, 7, 8), steps())
        tapLine()
        shot("2-live-folded")
        assertEquals("folded: the line alone", emptyList<Int>(), steps())
        assertEquals(0, shown("The switch goes through"))
        tapLine()
        shot("3-live-open")
        assertEquals((1..8).toList(), steps())
        tapLine()
        assertEquals(emptyList<Int>(), steps())
        // Away and back.
        rule.runOnUiThread { runBlocking { list.scrollToItem(20) } }
        rule.waitForIdle()
        rule.runOnUiThread { runBlocking { list.scrollToItem(0) } }
        rule.waitForIdle()
        assertEquals("still folded", emptyList<Int>(), steps())
        // Opened by hand, it stays open once the agent is done.
        tapLine()
        rule.runOnUiThread { live = false }
        rule.waitForIdle()
        assertEquals((1..8).toList(), steps())
        shot("4-done-open")
    }

    @Test fun aRunNobodyTouchedSettlesToItsLine() {
        show()
        rule.runOnUiThread { live = false }
        rule.waitForIdle()
        assertEquals(emptyList<Int>(), steps())
        shot("5-done")
    }

    @Test fun theSettingsSayHowItStarts() {
        show()
        set(FoldChange(tools = ToolExpand.Never))
        assertEquals(emptyList<Int>(), steps())
        shot("6-never")
        set(FoldChange(tools = ToolExpand.Always))
        assertEquals((1..8).toList(), steps())
        assertEquals("each one's details wait for a tap", 0, shown("-run Step1"))
        shot("7-always")
        set(FoldChange(tools = ToolExpand.Auto))
        assertEquals(1, shown("The switch goes through"))
        set(FoldChange(foldThinking = true))
        assertEquals("a live thought waits for a tap", 0, shown("The switch goes through"))
        assertEquals(listOf(6, 7, 8), steps())
        shot("8-fold-thinking")
    }

    /** Alma's own chat, by the same two settings. */
    @Test fun almasOwnChatStartsAsTheSettingsSay() {
        val parts = listOf("""{"type":"reasoning","text":"The page has to be read first.","state":"done"}""") +
            (1..4).map { """{"type":"tool-Bash","toolCallId":"c$it","state":"output-available","input":{"command":"go test ./pkg$it","description":"check $it"},"output":{"stdout":"ok","exitCode":0}}""" }
        var liveNow by mutableStateOf(true)
        val built = parts.mapIndexed { i, p -> me.yetone.alma.chat.Part.from(JsonValue.parse(p)!!, i) }
        rule.setContent {
            CompositionLocalProvider(LocalApp provides app, LocalDark provides false) {
                androidx.compose.foundation.layout.Box(Modifier.fillMaxSize().background(Theme.Surface.background)) {
                    androidx.compose.foundation.layout.Column(Modifier.padding(16.dp, 60.dp)) {
                        me.yetone.alma.chat.ActivitySegment(built, live = liveNow, holdOpen = false, messageDuration = null)
                    }
                }
            }
        }
        shot("own-1-auto-live")
        set(FoldChange(tools = ToolExpand.Never))
        shot("own-2-folded-live")
        assertEquals("folded while it runs", 0, shown("check 1"))
        set(FoldChange(tools = ToolExpand.Always))
        liveNow = false
        shot("own-3-expanded-done")
        assertEquals("open when done", 1, shown("check 1"))
        set(FoldChange(foldThinking = true))
        shot("own-4-expanded-fold-thinking")
        assertEquals(1, shown("check 1"))
        assertEquals("the thought waits for a tap", 0, shown("The page has to be read"))
    }
}
