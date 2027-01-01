package me.yetone.alma.chat

import android.content.Intent
import android.graphics.Bitmap
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.asAndroidBitmap
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.captureToImage
import androidx.compose.ui.test.hasSetTextAction
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onRoot
import androidx.compose.ui.test.performTextClearance
import androidx.compose.ui.test.performTextInput
import androidx.compose.ui.test.performTouchInput
import androidx.compose.ui.unit.dp
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import me.yetone.alma.app.AppModel
import me.yetone.alma.app.LocalApp
import me.yetone.alma.design.LocalDark
import me.yetone.alma.design.Theme
import me.yetone.alma.support.DevFlags
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import java.io.File

/** The empty field has a mic of its own at its end: one tap dictates into
 *  it, with no word typed first (Discord: watsonldac). */
@RunWith(AndroidJUnit4::class)
class ComposerFieldMicTest {
    @get:Rule val rule = createComposeRule()

    private fun shot(name: String) {
        rule.mainClock.advanceTimeBy(600)
        val dir = InstrumentationRegistry.getInstrumentation().targetContext.getExternalFilesDir("composer-shots")!!
        val bmp = rule.onRoot().captureToImage().asAndroidBitmap()
        File(dir, "$name.png").outputStream().use { bmp.compress(Bitmap.CompressFormat.PNG, 100, it) }
    }

    @Test fun oneTapDictates() {
        DevFlags.load(Intent().putExtra("ALMA_DEV_DICTATION_SAMPLE", "1"))
        rule.mainClock.autoAdvance = false
        val app = AppModel()
        val model = ThreadModel.draft("draft-field-mic", null, app, lazy = true)
        rule.setContent {
            CompositionLocalProvider(LocalApp provides app, LocalDark provides false) {
                Column(Modifier.fillMaxWidth().background(Theme.Personal.page).padding(vertical = 24.dp)) { ComposerView(model) }
            }
        }
        val field = rule.onNode(hasSetTextAction())
        val mic = rule.onNodeWithTag("composerFieldMic")
        shot("mic-empty")
        mic.assertIsDisplayed()
        val m = mic.fetchSemanticsNode().boundsInRoot
        val send = rule.onNodeWithContentDescription("Send").fetchSemanticsNode().boundsInRoot
        assertTrue("the mic overlaps Send: $m vs $send", !m.overlaps(send))
        // Over Send, not beside its middle (X: @LockUrLep).
        assertEquals("the mic stands off Send's middle: $m vs $send", send.center.x, m.center.x, 1.5f)

        // A word typed: the field's end is Optimize's, the mic goes above.
        field.performTextInput("h")
        rule.mainClock.advanceTimeBy(600)
        mic.assertDoesNotExist()
        field.performTextClearance()
        rule.mainClock.advanceTimeBy(600)
        mic.assertIsDisplayed()

        mic.performTouchInput { down(center) }
        rule.mainClock.advanceTimeBy(50)
        mic.performTouchInput { up() }
        rule.mainClock.advanceTimeBy(600)
        rule.onNodeWithContentDescription("Cancel dictation").assertIsDisplayed()
        mic.assertDoesNotExist()
        shot("mic-dictating")
    }
}
