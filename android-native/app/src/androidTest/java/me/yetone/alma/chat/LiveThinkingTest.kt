package me.yetone.alma.chat

import android.graphics.Bitmap
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.asAndroidBitmap
import androidx.compose.ui.test.captureToImage
import androidx.compose.ui.test.getUnclippedBoundsInRoot
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.onRoot
import androidx.compose.ui.unit.dp
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import me.yetone.alma.design.IosFont
import me.yetone.alma.design.Theme
import me.yetone.alma.design.italic
import org.junit.After
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import java.io.File

/** Thinking that is open is translated like the reply (Discord: jujuxia). */
@RunWith(AndroidJUnit4::class)
class LiveThinkingTest {
    @get:Rule val rule = createComposeRule()
    private val was = LiveTranslator.mode

    @After fun back() = rule.runOnUiThread { LiveTranslator.mode = was }

    @Test fun eachParagraphHasItsTranslationUnderIt() {
        val first = "The tap lands before the menu has opened, so nothing answers it."
        val second = "Waiting for the button itself should be enough to settle the test."
        val one = "点按发生在菜单打开之前，所以没有东西响应它。"
        val two = "只要等按钮本身出现，测试应该就稳定了。"
        var shown by mutableStateOf(LiveMode.Original)
        rule.runOnUiThread {
            LiveTranslator.adopt("auto", "zh-Hans")
            LiveTranslator.take(listOf(first, second), listOf(one, two), listOf(false, false))
            LiveTranslator.mode = shown
        }
        rule.setContent {
            Box(Modifier.fillMaxWidth().background(Theme.Surface.background).padding(24.dp)) {
                LiveThinking(first + "\n\n" + second, live = false, IosFont.footnote.italic, Theme.Text.secondary)
            }
        }
        rule.onNodeWithText(first + "\n\n" + second).assertExists()
        rule.onNodeWithText(one).assertDoesNotExist()

        fun show(mode: LiveMode) {
            rule.runOnUiThread { shown = mode; LiveTranslator.mode = mode }
            rule.waitForIdle()
            val bmp = rule.onRoot().captureToImage().asAndroidBitmap()
            val dir = InstrumentationRegistry.getInstrumentation().targetContext.getExternalFilesDir("lt-shots")!!
            File(dir, "thinking-${mode.name.lowercase()}.png").outputStream().use { bmp.compress(Bitmap.CompressFormat.PNG, 100, it) }
        }
        show(LiveMode.Bilingual)
        val tops = listOf(first, one, second, two).map { rule.onNodeWithText(it).getUnclippedBoundsInRoot().top.value }
        assertTrue("each under its own paragraph: $tops", tops == tops.sorted() && tops.toSet().size == 4)

        show(LiveMode.Translation)
        rule.onNodeWithText(first).assertDoesNotExist()
        rule.onNodeWithText(one).assertExists()
        rule.onNodeWithText(two).assertExists()
    }
}
