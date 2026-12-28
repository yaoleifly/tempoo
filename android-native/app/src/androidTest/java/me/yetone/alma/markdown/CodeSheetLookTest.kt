package me.yetone.alma.markdown

import android.graphics.Bitmap
import android.os.SystemClock
import androidx.activity.compose.setContent
import androidx.compose.foundation.ScrollState
import androidx.compose.foundation.background
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.wrapContentHeight
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import androidx.test.core.app.ActivityScenario
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import me.yetone.alma.app.AlmaActivity
import me.yetone.alma.design.LocalDark
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith

/** [CodeSheet] looks as the text it stands for, wherever a list or a page has it (postmortem/567). */
@RunWith(AndroidJUnit4::class)
class CodeSheetLookTest {
    private val inst = InstrumentationRegistry.getInstrumentation()

    private fun code(n: Int) = (1..n).joinToString("\n") { i ->
        if (i % 9 == 0) "" else "\t".repeat(i % 4) + "let row$i = Row(id: $i, title: \"Row number $i\", height: ${20 + i % 7})" + (if (i % 5 == 0) " // é → $i" else "")
    }

    private fun picture(): Bitmap {
        inst.waitForIdleSync()
        SystemClock.sleep(350)
        return inst.uiAutomation.takeScreenshot().copy(Bitmap.Config.ARGB_8888, false)
    }

    /** Pixels that differ below the status bar, and the first row one is in. */
    private fun differ(a: Bitmap, b: Bitmap): Pair<Int, Int> {
        assertEquals(a.width to a.height, b.width to b.height)
        val x = IntArray(a.width * a.height).also { a.getPixels(it, 0, a.width, 0, 0, a.width, a.height) }
        val y = IntArray(a.width * a.height).also { b.getPixels(it, 0, a.width, 0, 0, a.width, a.height) }
        val off = (150 * a.width until x.size - 80 * a.width).filter { x[it] != y[it] }
        return off.size to (off.firstOrNull()?.div(a.width) ?: -1)
    }

    /** Dark or coloured pixels: whether there is text at all. */
    private fun ink(b: Bitmap, top: Int, bottom: Int): Int {
        val x = IntArray(b.width * (bottom - top)).also { b.getPixels(it, 0, b.width, 0, top, b.width, bottom - top) }
        return x.count { (it shr 16 and 255) + (it shr 8 and 255) + (it and 255) < 450 }
    }

    private fun page(dark: Boolean = false, content: @Composable () -> Unit, then: (ActivityScenario<AlmaActivity>) -> Unit) =
        ActivityScenario.launch(AlmaActivity::class.java).use { sc ->
            sc.onActivity { a ->
                a.setContent {
                    CompositionLocalProvider(LocalDark provides dark, androidx.compose.material3.LocalContentColor provides if (dark) Color.White else Color.Black) {
                        Box(Modifier.fillMaxSize().background(if (dark) Color.Black else Color.White).padding(top = 60.dp)) { content() }
                    }
                }
            }
            then(sc)
        }

    /** The code as one text and as its rows, by turns. */
    @Composable private fun Both(code: String, language: String, old: Boolean, across: ScrollState = ScrollState(0)) =
        Box(Modifier.horizontalScroll(across).wrapContentHeight(Alignment.Top, unbounded = true)) {
            if (old) Box(Modifier.padding(12.dp)) { HighlightedCode(code, language, false) } else CodeSheet(code, language, false, Modifier.padding(12.dp))
        }

    private fun same(what: String, a: Bitmap, b: Bitmap) {
        val d = differ(a, b)
        if (d.first > 0) for ((n, p) in listOf("old" to a, "new" to b)) java.io.FileOutputStream(java.io.File(inst.targetContext.getExternalFilesDir(null), "code-${what.filter { it.isLetterOrDigit() }}-$n.png")).use { p.compress(Bitmap.CompressFormat.PNG, 90, it) }
        assertTrue("$what: ${d.first} pixels differ, the first in row ${d.second}", d.first == 0)
        assertTrue("$what: there is text", ink(a, 150, a.height) > 2_000)
    }

    private fun look(code: String, language: String, dark: Boolean) {
        val old = mutableStateOf(true)
        page(dark, { Both(code, language, old.value) }) { sc ->
            val a = picture()
            sc.onActivity { old.value = false }
            same("$language ${if (dark) "dark" else "light"}", a, picture())
        }
    }

    @Test fun rowsLookAsTheText() {
        look(code(20), "swift", false)
        look(code(60), "swift", true)
        look(code(60), "", false)
        look((1..50).joinToString("\n") { "- **row** $it with `code` and _words_ [a link](http://a.b/$it)" }, "markdown", false)
    }

    @Test fun aListShowsTheSameRowsAnywhere() {
        val code = code(700)
        val old = mutableStateOf(true)
        val list = LazyListState()
        page(content = { LazyColumn(state = list) { item { Box(Modifier.height(300.dp)) }; item { Both(code, "text", old.value) }; item { Box(Modifier.height(900.dp)) } } }) { sc ->
            val at = listOf(0, 700, 5_003, 20_111, 34_000)
            fun all() = at.map { y -> inst.runOnMainSync { list.requestScrollToItem(0, y) }; picture() }
            val a = all()
            sc.onActivity { old.value = false }
            val b = all()
            for (i in at.indices) same("at ${at[i]}", a[i], b[i])
            // And small steps after a long way: each has its rows in the frame that shows it.
            inst.runOnMainSync { list.requestScrollToItem(0, 9_000) }
            repeat(40) { inst.runOnMainSync { list.dispatchRawDelta(211f) } }
            val c = picture()
            sc.onActivity { old.value = true }
            same("after steps", picture(), c)
        }
    }

    @Test fun aRowLongerThanTheScreenIsWholeSideways() {
        val row = (1..900).joinToString(" ") { "word$it" }
        val code = "short\n$row\nlet a = 1\n${row.replace(" ", "_")}\nend"
        val old = mutableStateOf(true)
        val across = ScrollState(0)
        page(content = { Both(code, "", old.value, across) }) { sc ->
            val at = listOf(0, 900, 7_777, 60_003)
            fun all() = at.map { x -> inst.runOnMainSync { across.dispatchRawDelta((x - across.value).toFloat()) }; picture() }
            val a = all(); val wide = across.maxValue
            sc.onActivity { old.value = false }
            val b = all()
            assertEquals(wide.toFloat(), across.maxValue.toFloat(), 100f)
            for (i in at.indices) assertTrue("there is text at ${at[i]}", ink(b[i], 200, 700) > ink(a[i], 200, 700) * 0.97)
            same("at the start", a[0], b[0])
        }
    }

    @Test fun rowsWithChineseAreAsHighAsTheOthers() {
        val heights = listOf("let a = 1\n".repeat(30), "let a = 1 // 中文\n".repeat(30), "\uD83D\uDE42 中文\n".repeat(30)).map { code ->
            var h = 0
            page(content = { Box(Modifier.horizontalScroll(ScrollState(0))) { CodeSheet(code, "swift", false, Modifier.onSizeChanged { h = it.height }) } }) { picture() }
            h
        }
        assertEquals(1, heights.toSet().size)
        assertTrue(heights[0] > 0)
    }

    @Test fun codeBeingWrittenEndsAsTheTextItIs() {
        val lines = code(120).split("\n")
        val at = mutableIntStateOf(30)
        val written = mutableStateOf(true)
        val list = LazyListState()
        page(content = {
            val clock = androidx.compose.runtime.remember { WritingClock() }
            CompositionLocalProvider(LocalWritingClock provides clock) {
                LazyColumn(state = list, reverseLayout = true) {
                    item {
                        val code = lines.subList(0, at.intValue).joinToString("\n")
                        androidx.compose.runtime.SideEffect { clock.now = SystemClock.uptimeMillis() }
                        Box(Modifier.horizontalScroll(ScrollState(0))) { if (written.value) CodeSheet(code, "text", true, Modifier.padding(12.dp)) else Box(Modifier.padding(12.dp)) { HighlightedCode(code, "text", false) } }
                    }
                }
            }
            androidx.compose.runtime.LaunchedEffect(Unit) { while (true) androidx.compose.runtime.withFrameMillis { clock.now = SystemClock.uptimeMillis() } }
        }) { sc ->
            repeat(45) { inst.runOnMainSync { at.intValue += 2 }; SystemClock.sleep(20) }
            SystemClock.sleep(600)
            val a = picture()
            sc.onActivity { written.value = false }
            same("written", picture(), a)
        }
    }

    /** A page that comes in from the side brings its code along. */
    @Test fun codeBesideTheScreenIsThereWhenItComesIn() {
        val x = mutableIntStateOf(3_000)
        val old = mutableStateOf(false)
        page(content = { Box(Modifier.offset { IntOffset(x.intValue, 0) }) { Both(code(60), "", old.value) } }) { sc ->
            picture()
            inst.runOnMainSync { x.intValue = 0 }
            val a = picture()
            sc.onActivity { old.value = true }
            same("slid in", picture(), a)
        }
    }
}
