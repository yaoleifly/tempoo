package me.yetone.alma.chat

import android.graphics.Bitmap
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.click
import androidx.compose.ui.test.percentOffset
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performTouchInput
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import me.yetone.alma.design.LocalDark
import me.yetone.alma.design.Theme
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import java.io.File

/** The model sheet (the model in use highlighted, its thinking level
 *  beside it) and the thinking-level page, to look at by eye. */
@RunWith(AndroidJUnit4::class)
class ModelSheetShotTest {
    @get:Rule val rule = createComposeRule()

    private val models = listOf(
        ModelInfo("anthropic", "Anthropic", "claude-opus-5-5", "Claude Opus 5.5", true, true, listOf("low", "medium", "high", "xhigh", "max"), fast = true),
        ModelInfo("anthropic", "Anthropic", "claude-sonnet-5-5", "Claude Sonnet 5.5", true, true, emptyList()),
        ModelInfo("anthropic", "Anthropic", "claude-haiku-5-5", "Claude Haiku 5.5", false, true, emptyList()),
        ModelInfo("openai", "OpenAI", "gpt-5.5", "GPT-5.5", true, true, emptyList()),
        ModelInfo("openai", "OpenAI", "gpt-5.5-mini", "GPT-5.5 mini", true, false, emptyList()),
        ModelInfo("codex", "Codex", "gpt-6.2-sol", "GPT-6.2 Sol", true, true, listOf("low", "medium", "high"), fast = true, ultrafast = true, agent = true),
        ModelInfo("google", "Google", "gemini-3-pro", "Gemini 3 Pro", true, true, emptyList()),
    )

    private fun state(tag: String) =
        rule.onNodeWithTag(tag).fetchSemanticsNode().config[SemanticsProperties.StateDescription]

    @Test fun sheet() {
        var dark by mutableStateOf(false)
        var effort by mutableStateOf("medium")
        var round by mutableStateOf(0)
        var current by mutableStateOf("anthropic:claude-opus-5-5")
        var speed by mutableStateOf(ComposerSpeed.Fast)
        rule.setContent {
            CompositionLocalProvider(LocalDark provides dark) {
                Box(Modifier.fillMaxSize().background(Theme.Personal.page))
                key(round) {
                    ModelSheet(models, emptyList(), current, effort, {}, { effort = it }, {}, speed = speed, onSpeed = { speed = it })
                }
            }
        }
        val dir = InstrumentationRegistry.getInstrumentation().targetContext.getExternalFilesDir("model-shots")!!
        fun save(name: String) {
            rule.waitForIdle()
            Thread.sleep(900)
            val bmp = InstrumentationRegistry.getInstrumentation().uiAutomation.takeScreenshot()
            File(dir, "$name.png").outputStream().use { bmp.compress(Bitmap.CompressFormat.PNG, 100, it) }
        }
        for (scheme in listOf("light", "dark")) {
            dark = scheme == "dark"
            effort = "medium"
            current = "anthropic:claude-opus-5-5"
            speed = ComposerSpeed.Fast
            round++
            save("models-1-sheet-$scheme")
            assertEquals("Medium", state("modelEffort"))
            rule.onNodeWithTag("modelEffort").performClick()
            save("models-2-effort-$scheme")
            rule.onNodeWithTag("effortSlider").performTouchInput { click(percentOffset(0.95f, 0.5f)) }
            save("models-3-effort-max-$scheme")
            assertEquals("max", effort)
            // Codex's three speeds (Discord: jimmy).
            current = "codex:gpt-6.2-sol"
            effort = "medium"
            round++
            rule.onNodeWithText("Ultrafast").performClick()
            save("models-4-speeds-$scheme")
            assertEquals(ComposerSpeed.Ultrafast, speed)
            rule.onNodeWithTag("modelEffort").performClick()
            save("models-5-speeds-effort-$scheme")
            rule.onNodeWithText("Standard").performClick()
            rule.waitForIdle()
            assertEquals(ComposerSpeed.Standard, speed)
        }
    }
}
