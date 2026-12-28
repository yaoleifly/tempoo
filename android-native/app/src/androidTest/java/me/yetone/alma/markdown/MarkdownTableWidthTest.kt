package me.yetone.alma.markdown

import android.graphics.Bitmap
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.width
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.asAndroidBitmap
import androidx.compose.ui.test.captureToImage
import androidx.compose.ui.test.getUnclippedBoundsInRoot
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.onRoot
import androidx.compose.ui.test.performScrollTo
import androidx.compose.ui.unit.dp
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import me.yetone.alma.design.LocalDark
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import java.io.File

/** A table in a message fills the row when it is narrower and scrolls
 *  sideways when it is wider, without a composition of its own to learn the
 *  row's width (postmortem/422). */
@RunWith(AndroidJUnit4::class)
class MarkdownTableWidthTest {
    @get:Rule val rule = createComposeRule()

    private fun show(markdown: String) = rule.setContent {
        CompositionLocalProvider(LocalDark provides false) { Box(Modifier.width(300.dp)) { MarkdownText(markdown) } }
    }

    @Test fun aNarrowTableFillsTheRow() {
        show("| aa | bb |\n| - | - |\n| 1 | 2 |")
        // Two columns share the 300 dp; a cell's text starts 12 dp in.
        assertEquals(12f, rule.onNodeWithText("aa").getUnclippedBoundsInRoot().left.value, 1f)
        assertEquals(162f, rule.onNodeWithText("bb").getUnclippedBoundsInRoot().left.value, 1.5f)
        assertEquals(288f, rule.onNodeWithText("bb").getUnclippedBoundsInRoot().right.value, 1.5f)
    }

    @Test fun aWideTableScrolls() {
        val long = "word ".repeat(12).trim()
        show("| $long | $long x | end |\n| - | - | - |\n| 1 | 2 | 3 |")
        val end = rule.onNodeWithText("end")
        assertTrue(end.getUnclippedBoundsInRoot().left > 300.dp)
        end.performScrollTo()
        assertTrue(end.getUnclippedBoundsInRoot().right <= 300.dp)
    }

    /** A sentence in a cell takes more lines, not a table screens wide (Discord: 许浩然). */
    @Test fun aSentenceWrapsWhereItsColumnEnds() {
        val sentence = "先把下载好的安装包校验一遍，再替换旧的版本，最后重新启动，整个过程里正在进行的对话都不会断开"
        show("| 步骤 | 说明 |\n| - | - |\n| 更新 | $sentence |\n| 完成 | 好了 |")
        val cell = rule.onNodeWithText(sentence).getUnclippedBoundsInRoot()
        // 72 dp for the short column, the rest for the long one.
        assertEquals(84f, cell.left.value, 1.5f)
        assertTrue("${cell.right}", cell.right <= 288.5.dp)
        assertTrue("${cell.bottom - cell.top}", cell.bottom - cell.top >= 60.dp)
        shoot("table-two.png")
    }

    @Test fun threeSentencesAreReadableAndScroll() {
        val long = "word ".repeat(12).trim()
        show("| a | b | c |\n| - | :-: | -: |\n| $long | $long x | $long y |")
        val last = rule.onNodeWithText("$long y")
        val at = last.getUnclippedBoundsInRoot()
        assertEquals(372f, at.left.value, 1.5f)
        assertEquals(528f, at.right.value, 1.5f)
        last.performScrollTo()
        assertTrue(last.getUnclippedBoundsInRoot().right <= 300.dp)
        shoot("table-three.png")
    }

    private fun shoot(name: String) {
        val dir = InstrumentationRegistry.getInstrumentation().targetContext.getExternalFilesDir("table-shots")!!
        File(dir, name).outputStream().use {
            rule.onRoot().captureToImage().asAndroidBitmap().compress(Bitmap.CompressFormat.PNG, 100, it)
        }
    }
}
