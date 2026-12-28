package me.yetone.alma.design

import android.graphics.Bitmap
import android.os.SystemClock
import androidx.activity.compose.setContent
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.mutableStateOf
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import androidx.test.core.app.ActivityScenario
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import me.yetone.alma.app.AlmaActivity
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith

/** [iosSection]'s rows look as [IosSection]'s, and only those near the screen are made (postmortem/571). */
@RunWith(AndroidJUnit4::class)
class LazySectionLookTest {
    private val inst = InstrumentationRegistry.getInstrumentation()

    @Composable private fun Row(rows: List<String>, i: Int) = IosRow(
        onClick = {}, separator = i < rows.lastIndex, separatorInset = 50.dp, contentPadding = PaddingValues(horizontal = 16.dp, vertical = 11.dp),
    ) { T(rows[i], IosFont.body, Theme.Text.primary, Modifier.weight(1f), maxLines = 1); DisclosureChevron() }

    private fun picture(): IntArray {
        inst.waitForIdleSync()
        SystemClock.sleep(400)
        val b = inst.uiAutomation.takeScreenshot().copy(Bitmap.Config.ARGB_8888, false)
        // Below the status bar, above the gesture bar.
        return IntArray(b.width * (b.height - 230)).also { b.getPixels(it, 0, b.width, 0, 150, b.width, b.height - 230) }
    }

    /** More than the last step of a rounded corner's edge, which is drawn on its own in one and with the card in the other. */
    private fun far(a: Int, b: Int) = listOf(16, 8, 0).any { kotlin.math.abs((a shr it and 255) - (b shr it and 255)) > 3 }

    private fun page(dark: Boolean, content: @Composable () -> Unit, then: (ActivityScenario<AlmaActivity>) -> Unit) =
        ActivityScenario.launch(AlmaActivity::class.java).use { sc ->
            sc.onActivity { a ->
                a.setContent {
                    CompositionLocalProvider(LocalDark provides dark) {
                        Box(Modifier.fillMaxSize().background(Theme.Surface.grouped).padding(top = 60.dp)) { content() }
                    }
                }
            }
            then(sc)
        }

    private fun same(dark: Boolean, n: Int, footer: String?) {
        val rows = (1..n).map { "Row $it" + if (it % 3 == 0) " 文件夹" else "" }
        val lazy = mutableStateOf(false)
        page(dark, {
            if (lazy.value) LazyColumn(Modifier.fillMaxSize()) {
                iosSection(rows, { it }, footer) { i, _ -> Row(rows, i) }
                item { IosSection { Row(listOf("After"), 0) } }
            } else Column(Modifier.fillMaxSize().verticalScroll(rememberScrollState())) {
                IosSection(footer = footer) { rows.forEachIndexed { i, _ -> Row(rows, i) } }
                IosSection { Row(listOf("After"), 0) }
            }
        }) {
            val was = picture()
            inst.runOnMainSync { lazy.value = true }
            val now = picture()
            assertTrue("something is drawn", was.toSet().size > 8)
            val w = inst.targetContext.resources.displayMetrics.widthPixels
            val off = was.indices.filter { far(was[it], now[it]) }
            assertEquals("$n rows, dark $dark, footer $footer: rows ${off.map { it / w + 150 }.distinct().take(12)} from x ${off.minOfOrNull { it % w }} to ${off.maxOfOrNull { it % w }}, " +
                off.take(3).joinToString { "%x→%x".format(was[it], now[it]) }, 0, off.size)
        }
    }

    @Test fun oneRow() { same(false, 1, null); same(true, 1, "A footer that says what the rows are.") }
    @Test fun aFewRows() { same(false, 7, "A footer that says what the rows are."); same(true, 7, null) }
    @Test fun moreThanAScreen() { same(false, 60, null); same(true, 60, null) }

    @Test fun onlyRowsNearTheScreenAreMade() {
        val rows = (1..2_000).map { "Row $it" }
        val made = HashSet<Int>()
        val list = LazyListState()
        page(false, { LazyColumn(Modifier.fillMaxSize(), list) { iosSection(rows, { it }) { i, _ -> made += i; Row(rows, i) } } }) {
            picture()
            assertTrue("made ${made.size}", made.size in 10..40)
            inst.runOnMainSync { list.requestScrollToItem(1_999) }
            picture()
            assertTrue("the last row is made", 1_999 in made)
            assertTrue("made ${made.size}", made.size < 90)
        }
    }

    /** A computer may send a name twice; the lazy list would stop the app at the second. */
    @Test fun twoRowsMayHaveOneKey() {
        val rows = listOf("a", "b", "a", "a", "c")
        page(false, { LazyColumn(Modifier.fillMaxSize()) { iosSection(rows, { it }) { i, _ -> Row(rows, i) } } }) { assertTrue(picture().toSet().size > 8) }
    }
}
