package me.yetone.alma.chat

import android.content.ClipboardManager
import android.os.SystemClock
import android.view.KeyEvent
import androidx.activity.ComponentActivity
import androidx.compose.foundation.ScrollState
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.platform.LocalTextToolbar
import androidx.compose.ui.platform.TextToolbar
import androidx.compose.ui.platform.TextToolbarStatus
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.test.ExperimentalTestApi
import androidx.compose.ui.test.SemanticsNodeInteraction
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.longClick
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.performTouchInput
import androidx.compose.ui.text.TextLayoutResult
import androidx.compose.ui.unit.dp
import androidx.core.view.WindowCompat
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.StandardTestDispatcher
import me.yetone.alma.artifacts.CodeSelection
import me.yetone.alma.artifacts.DiffSides
import me.yetone.alma.artifacts.RowLook
import me.yetone.alma.artifacts.codeItems
import me.yetone.alma.artifacts.diffItems
import me.yetone.alma.artifacts.rememberCode
import me.yetone.alma.artifacts.rememberDiffLook
import me.yetone.alma.artifacts.rememberDiffs
import me.yetone.alma.artifacts.rememberRowLook
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.ProvideGlass
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith

/** A tool's sheet builds its code as it scrolls, and what is copied out of it is the code's own lines (postmortem 516). */
@RunWith(AndroidJUnit4::class)
class ToolSheetCodeTest {
    // Effects go on on the main thread, as in the app: the rule's own dispatcher
    // goes on where the background work ended, in the middle of a measure.
    @OptIn(ExperimentalTestApi::class, ExperimentalCoroutinesApi::class)
    @get:Rule val rule = createAndroidComposeRule<ComponentActivity>(StandardTestDispatcher())
    private val instrumentation = InstrumentationRegistry.getInstrumentation()
    private lateinit var diffLook: RowLook

    /** The floating menu's buttons, without the floating menu. */
    private class Bar : TextToolbar {
        var copy: (() -> Unit)? = null
        var all: (() -> Unit)? = null
        override var status = TextToolbarStatus.Hidden
        override fun hide() { status = TextToolbarStatus.Hidden }
        override fun showMenu(rect: Rect, onCopyRequested: (() -> Unit)?, onPasteRequested: (() -> Unit)?, onCutRequested: (() -> Unit)?, onSelectAllRequested: (() -> Unit)?) {
            copy = onCopyRequested; all = onSelectAllRequested; status = TextToolbarStatus.Shown
        }
        override fun showMenu(rect: Rect, onCopyRequested: (() -> Unit)?, onPasteRequested: (() -> Unit)?, onCutRequested: (() -> Unit)?, onSelectAllRequested: (() -> Unit)?, onAutofillRequested: (() -> Unit)?) =
            showMenu(rect, onCopyRequested, onPasteRequested, onCutRequested, onSelectAllRequested)
    }

    @Before fun page() {
        rule.runOnUiThread { WindowCompat.setDecorFitsSystemWindows(rule.activity.window, false) }
        rule.waitUntil(5_000) { rule.runOnUiThread { rule.activity.hasWindowFocus() } }
    }

    private fun has(text: String) = rule.onAllNodesWithText(text, substring = true).fetchSemanticsNodes().isNotEmpty()

    private fun block(text: String): SemanticsNodeInteraction {
        rule.waitUntil(5_000) { has(text) }
        return rule.onAllNodesWithText(text, substring = true)[0]
    }

    private fun clip() = rule.runOnUiThread { rule.activity.getSystemService(ClipboardManager::class.java).primaryClip?.getItemAt(0)?.text?.toString() }!!

    private fun SemanticsNodeInteraction.layout(): TextLayoutResult {
        val out = ArrayList<TextLayoutResult>()
        val action = fetchSemanticsNode().config[SemanticsActions.GetTextLayoutResult].action!!
        rule.runOnUiThread { action(out) }
        return out[0]
    }

    private val list = LazyListState()
    private val sideways = List(2) { ScrollState(0) }

    private fun change(sides: DiffSides, output: String, all: String = "everything", bar: Bar? = null) = rule.setContent {
        @androidx.compose.runtime.Composable fun body() = Box(Modifier.fillMaxSize().padding(top = 80.dp)) {
            // A file without colours: when they arrive, the text is another one and a selection in it ends.
            val diffs = rememberDiffs("a.txt", listOf(sides))
            val look = rememberDiffLook().also { diffLook = it }
            val code by rememberCode(output)
            val codeLook = rememberRowLook(IosFont.code)
            CodeSelection({ all }) {
                LazyColumn(state = list) {
                    diffItems("d", diffs[0], look, sideways[0])
                    codeItems("o", "Output", code, codeLook, sideways[1], 18.dp)
                }
            }
        }
        ProvideGlass { if (bar == null) body() else CompositionLocalProvider(LocalTextToolbar provides bar) { body() } }
    }

    @Test fun aCopyAcrossTextsIsTheChangesLines() {
        val old = (1..12).map { "alpha$it" }
        val new = old.map { if (it == "alpha6") "beta6" else it }
        change(DiffSides(old.joinToString("\n"), new.joinToString("\n")), "out")
        val first = block("alpha3")
        val row = diffLook.row.toFloat()
        val x = rule.density.density * 60
        first.performTouchInput { down(Offset(20f, row * 0.5f)); advanceEventTime(900); move() }
        rule.waitForIdle()
        first.performTouchInput { for (i in 1..9) { moveTo(Offset(x, row * (0.5f + i))); advanceEventTime(16) }; up() }
        rule.waitForIdle()
        val at = SystemClock.uptimeMillis()
        for (a in listOf(KeyEvent.ACTION_DOWN, KeyEvent.ACTION_UP)) instrumentation.sendKeySync(KeyEvent(at, at, a, KeyEvent.KEYCODE_C, 0, KeyEvent.META_CTRL_ON))
        rule.waitForIdle()
        val got = clip().split("\n")
        // Three unchanged lines, the two of the change, and on: no numbers, no signs.
        val shown = old.subList(2, 6) + "beta6" + old.subList(6, 9)
        assertTrue(got.toString(), got.size >= 6)
        assertEquals(shown.take(got.size - 1), got.dropLast(1))
        assertTrue(got.toString(), shown.getOrElse(got.size - 1) { "alpha10" }.startsWith(got.last()))
    }

    @Test fun selectAllCopiesTheWholeSheetAndAnotherSelectionOnlyItself() {
        val bar = Bar()
        val text = (1..400).joinToString("\n") { "written$it" }
        change(DiffSides("", text), (1..400).joinToString("\n") { "printed$it" }, all = "the whole sheet", bar = bar)
        block("written1").performTouchInput { longClick(Offset(30f, diffLook.row * 0.5f)) }
        rule.waitUntil(3_000) { bar.all != null }
        // As the floating menu does it: the button, then the menu is gone.
        rule.runOnUiThread { bar.all!!(); bar.hide() }
        rule.waitUntil(3_000) { bar.status == TextToolbarStatus.Shown && bar.all == null }
        // It scrolls on, and what was selected goes out of the list.
        rule.runOnUiThread { list.requestScrollToItem(60) }
        rule.waitForIdle()
        rule.runOnUiThread { bar.copy!!(); bar.hide() }
        rule.waitForIdle()
        assertEquals("the whole sheet", clip())
        block("printed").performTouchInput { longClick(Offset(30f, height * 0.5f)) }
        rule.waitUntil(3_000) { bar.all != null }
        rule.runOnUiThread { bar.copy!!() }
        rule.waitForIdle()
        assertTrue(clip(), Regex("printed\\d+").matches(clip()))
    }

    @Test fun everyLineIsOneRowWhateverIsInIt() {
        val odd = listOf("plain", "", "carriage\r", "separator\u2028inside", "feed\u000Cinside", "中文 and 日本語", "😀 emoji", "\ttab")
        change(DiffSides("", odd.joinToString("\n")), odd.joinToString("\n"))
        for (word in listOf("plain")) {
            block(word)
            val nodes = rule.onAllNodesWithText(word, substring = true)
            for (i in 0 until nodes.fetchSemanticsNodes().size) {
                val l = nodes[i].layout()
                assertEquals(odd.size, l.lineCount)
                val row = l.size.height / odd.size
                for (n in 0 until l.lineCount) assertEquals("row $n", (n * row).toFloat(), l.getLineTop(n), 0.6f)
            }
        }
        assertEquals(diffLook.row * odd.size, block("plain").fetchSemanticsNode().size.height)
    }

    private fun tool(name: String, vararg input: Pair<String, Any?>, output: Any? = null) = Part(
        kind = PartKind.Tool, toolName = name, state = "output-available", toolCallId = "t",
        input = JsonValue.wrap(input.toMap()), output = JsonValue.wrap(output),
    )

    private fun sheet(part: Part) = rule.setContent {
        ProvideGlass { Box(Modifier.fillMaxSize()) { ToolDetailSheet(part) {} } }
    }

    @Test fun aLongFileWrittenIsBuiltAsItScrolls() {
        sheet(tool("Write", "file_path" to "/a/b.kt", "content" to (1..2_900).joinToString("\n") { "val number$it = $it" }, output = "ok"))
        block("val number1 ")
        assertTrue(rule.onAllNodesWithText("val number", substring = true).fetchSemanticsNodes().size < 20)
    }

    @Test fun aLineOfAnyLengthOpens() {
        sheet(tool("Edit", "file_path" to "/a/b.js", "old_string" to "let a = 1", "new_string" to "let b = \"" + "x".repeat(60_000) + "中文\"", output = "ok"))
        block("let b = ")
    }
}
