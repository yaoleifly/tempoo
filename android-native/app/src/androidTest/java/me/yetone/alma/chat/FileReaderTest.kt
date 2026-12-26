package me.yetone.alma.chat

import android.content.ClipboardManager
import android.graphics.Bitmap
import android.os.SystemClock
import android.view.KeyEvent
import android.view.ViewGroup
import android.view.inspector.WindowInspector
import androidx.activity.ComponentActivity
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.test.ExperimentalTestApi
import androidx.compose.ui.test.SemanticsNodeInteraction
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onAllNodesWithContentDescription
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performTouchInput
import androidx.compose.ui.unit.dp
import androidx.core.view.WindowCompat
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.test.StandardTestDispatcher
import me.yetone.alma.design.PageLayerView
import me.yetone.alma.design.ProvideGlass
import me.yetone.alma.markdown.MermaidBlockView
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import java.io.File

/** A text file opens as a layer of the page, a few rows to a text, and copies as the file's own lines (postmortem 512). */
@RunWith(AndroidJUnit4::class)
class FileReaderTest {
    // Effects go on on the main thread, as in the app: the rule's own dispatcher
    // goes on where the background work ended, in the middle of a measure.
    @OptIn(ExperimentalTestApi::class, ExperimentalCoroutinesApi::class)
    @get:Rule val rule = createAndroidComposeRule<ComponentActivity>(StandardTestDispatcher())
    private var diagram by mutableStateOf(false)
    private val flow = "flowchart TD\n  A[Phone] --> B{Relay}\n  B --> C[Mac]\n  B --> D[Server]"
    private val instrumentation = InstrumentationRegistry.getInstrumentation()
    private val content get() = rule.activity.findViewById<ViewGroup>(android.R.id.content)

    @Before fun page() {
        rule.runOnUiThread { WindowCompat.setDecorFitsSystemWindows(rule.activity.window, false) }
        rule.waitUntil(5_000) { rule.runOnUiThread { rule.activity.hasWindowFocus() } }
        rule.setContent {
            ProvideGlass {
                Box(Modifier.fillMaxSize().padding(top = 80.dp)) { if (diagram) MermaidBlockView("```mermaid\n$flow\n```", flow) }
                FileViewerHost()
            }
        }
        rule.waitForIdle()
    }

    @After fun close() = rule.runOnUiThread { FileViewer.close() }

    private fun layers() = rule.runOnUiThread { (0 until content.childCount).map(content::getChildAt).count { it is PageLayerView } }
    private fun windows() = rule.runOnUiThread { WindowInspector.getGlobalWindowViews().count { it !== rule.activity.window.decorView && it.isAttachedToWindow } }

    private fun show(name: String, text: String) {
        val file = File(rule.activity.cacheDir, name).apply { writeText(text) }
        runBlocking(Dispatchers.Main) { FileViewer.show(rule.activity, file) }
        rule.waitForIdle()
    }

    /** The text holding [row], its first block of eight. */
    private fun block(row: String): SemanticsNodeInteraction {
        rule.waitUntil(5_000) { rule.onAllNodesWithText(row, substring = true).fetchSemanticsNodes().isNotEmpty() }
        return rule.onNodeWithText(row, substring = true)
    }

    @Test fun aLogIsALayerOfThePageAndBackClosesIt() {
        show("a.log", (1..4000).joinToString("\n") { "entry number $it of the log" })
        block("entry number 1 of")
        assertEquals("a layer", 1, layers())
        assertEquals("no window", 0, windows())
        // Only what is near the screen is made, not the file.
        assertTrue(rule.onAllNodesWithText("entry number", substring = true).fetchSemanticsNodes().size < 20)
        rule.runOnUiThread { rule.activity.onBackPressedDispatcher.onBackPressed() }
        rule.waitForIdle()
        assertNull(FileViewer.shown)
        rule.waitUntil(3_000) { layers() == 0 }
    }

    @Test fun aMarkdownFileIsALayerToo() {
        show("a.md", "# Title\n\nSome words.")
        rule.waitUntil(5_000) { rule.onAllNodesWithText("Some words.", substring = true).fetchSemanticsNodes().isNotEmpty() }
        assertEquals(1, layers())
        assertEquals(0, windows())
    }

    @Test fun aDiagramFillsThePageAsALayer() {
        rule.runOnUiThread { diagram = true }
        rule.waitUntil(20_000) { rule.onAllNodesWithContentDescription("Diagram").fetchSemanticsNodes().firstOrNull()?.let { it.size.height > 400 } == true }
        rule.onNodeWithContentDescription("Diagram").performClick()
        rule.waitUntil(5_000) { layers() == 1 }
        assertEquals("no window", 0, windows())
        // Once the layer covers the page, the word "mermaid" at the left of
        // the small diagram's header is gone, and the big one is drawn.
        fun shot(): Bitmap? {
            rule.waitForIdle()
            return instrumentation.uiAutomation.takeScreenshot()?.copy(Bitmap.Config.ARGB_8888, false)
        }
        fun Bitmap.colours(from: Int, to: Int, wide: Int): Int {
            val row = IntArray(wide); val seen = HashSet<Int>()
            for (y in from until to step 3) { getPixels(row, 0, wide, 0, y, wide, 1); row.forEach(seen::add) }
            return seen.size
        }
        val top = (80 * rule.activity.resources.displayMetrics.density).toInt()
        val header = (30 * rule.activity.resources.displayMetrics.density).toInt()
        val word = (80 * rule.activity.resources.displayMetrics.density).toInt()
        rule.waitUntil(10_000) {
            val b = shot() ?: return@waitUntil false
            File(rule.activity.externalCacheDir, "diagram.png").outputStream().use { b.compress(Bitmap.CompressFormat.PNG, 100, it) }
            b.colours(top + 6, top + header, word) == 1 && b.colours(top + header, b.height * 3 / 4, b.width) > 8
        }
        rule.onNodeWithContentDescription("Close").performClick()
        rule.waitUntil(3_000) { layers() == 0 }
    }

    @Test fun aCopyAcrossBlocksAndACutLineIsTheFilesLines() {
        val long = "start-" + "0123456789".repeat(9) + "-finish"
        val lines = (1..5).map { "alpha$it" } + long + (6..20).map { "omega$it" }
        show("b.log", lines.joinToString("\n"))
        val first = block("alpha1")
        val row = with(rule.density) { me.yetone.alma.design.IosFont.code.lineHeight.toPx() }
        // From the second line, held, down past the block's end.
        first.performTouchInput { down(Offset(20f, row * 1.5f)); advanceEventTime(900); move() }
        rule.waitForIdle()
        first.performTouchInput { for (i in 1..12) { moveTo(Offset(60f, row * (1.5f + i))); advanceEventTime(16) }; up() }
        rule.waitForIdle()
        val at = SystemClock.uptimeMillis()
        instrumentation.sendKeySync(KeyEvent(at, at, KeyEvent.ACTION_DOWN, KeyEvent.KEYCODE_C, 0, KeyEvent.META_CTRL_ON))
        instrumentation.sendKeySync(KeyEvent(at, at, KeyEvent.ACTION_UP, KeyEvent.KEYCODE_C, 0, KeyEvent.META_CTRL_ON))
        rule.waitForIdle()
        val clip = rule.runOnUiThread { rule.activity.getSystemService(ClipboardManager::class.java).primaryClip?.getItemAt(0)?.text?.toString() }
        val got = clip!!.split("\n")
        assertEquals("alpha2", got.first())
        assertTrue(clip, got.size >= 7)
        assertEquals(clip, lines.subList(1, got.size), got.dropLast(1))
        assertTrue(clip, lines[got.size].startsWith(got.last()))
        assertTrue(clip, clip.none { it == '\u2063' || it == '\u2064' })
    }
}
