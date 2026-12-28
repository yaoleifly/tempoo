package me.yetone.alma.artifacts

import android.graphics.Bitmap
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.asAndroidBitmap
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.test.captureToImage
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.performClick
import androidx.compose.ui.unit.dp
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import me.yetone.alma.app.AppModel
import me.yetone.alma.app.LocalApp
import me.yetone.alma.design.LocalDark
import me.yetone.alma.design.ProvideGlass
import me.yetone.alma.design.Theme
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import java.io.File

/** On a Linux computer the phone's keys have Super where a Mac's have ⌘. */
@RunWith(AndroidJUnit4::class)
class ScreenSuperKeyTest {
    @get:Rule val rule = createComposeRule()

    private lateinit var live: ScreenLiveModel

    private fun show(preset: ScreenShortcutPreset, dark: Boolean = true) {
        val app = AppModel()
        live = ScreenLiveModel(app)
        rule.runOnUiThread { live.setShortcutPreset(preset) }
        rule.setContent {
            CompositionLocalProvider(LocalApp provides app, LocalDark provides dark) {
                ProvideGlass {
                    Column(
                        Modifier.fillMaxWidth().background(Theme.Surface.background).testTag("keys").padding(8.dp),
                        verticalArrangement = Arrangement.spacedBy(16.dp),
                    ) {
                        ScreenQuickRow(live, keyboardUp = true, composing = "", moreShown = false, onMore = {}, field = { Box(Modifier) }, onHide = null)
                        ScreenLaptopKeyboard(live, ScreenLaptopMetrics.of(520f, 330f))
                    }
                }
            }
        }
        rule.waitForIdle()
    }

    private fun shot(name: String) {
        val dir = File(InstrumentationRegistry.getInstrumentation().targetContext.getExternalFilesDir(null), "composer-shots").apply { mkdirs() }
        val picture = rule.onNodeWithTag("keys").captureToImage().asAndroidBitmap()
        File(dir, "$name.png").outputStream().use { picture.compress(Bitmap.CompressFormat.PNG, 100, it) }
    }

    @After fun back() = rule.runOnUiThread { live.setShortcutPreset(ScreenShortcutPreset.Auto) }

    @Test fun linuxHoldsSuper() {
        show(ScreenShortcutPreset.Linux)
        shot("super-off")
        rule.onNodeWithContentDescription("Super, off").performClick()
        rule.waitForIdle()
        assertEquals(setOf(ScreenModifier.Super), live.modifiers.held)
        shot("super-held")
        rule.onNodeWithContentDescription("Super, held for the next key").performClick()
        rule.waitForIdle()
        assertEquals(ScreenModifiers.Hold.Locked, live.modifiers.hold(ScreenModifier.Super))
        shot("super-locked")
        // The other keys come back: nothing stays held out of sight.
        rule.runOnUiThread { live.setShortcutPreset(ScreenShortcutPreset.Mac) }
        rule.waitForIdle()
        assertTrue(live.modifiers.held.isEmpty())
        rule.onNodeWithContentDescription("Command, off").assertExists()
    }

    @Test fun aMacKeepsCommand() {
        show(ScreenShortcutPreset.Mac, dark = false)
        rule.onNodeWithContentDescription("Command, off").assertExists()
        rule.onNodeWithContentDescription("Super, off").assertDoesNotExist()
        shot("super-mac")
    }
}
