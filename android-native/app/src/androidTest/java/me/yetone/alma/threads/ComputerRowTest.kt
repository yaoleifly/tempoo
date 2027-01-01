package me.yetone.alma.threads

import android.content.Intent
import android.graphics.Bitmap
import androidx.activity.ComponentActivity
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.Modifier
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.unit.dp
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import java.io.File
import me.yetone.alma.app.AppModel
import me.yetone.alma.app.LocalApp
import me.yetone.alma.app.shownLinkDot
import me.yetone.alma.design.Theme
import me.yetone.alma.support.DevFlags
import me.yetone.alma.support.L10n
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith

/** The computer over a chat list beside the page (an unfolded screen, a
 *  tablet): it was left out with only one paired, and with it the dot that
 *  tells whether the computer is reached (Discord: CHENTUOYAN). */
@RunWith(AndroidJUnit4::class)
class ComputerRowTest {
    @get:Rule val rule = createAndroidComposeRule<ComponentActivity>()

    @After fun restore() = flags("", "")

    private fun flags(url: String, route: String) =
        DevFlags.load(Intent().putExtra("ALMA_DEV_BASE_URL", url).putExtra("ALMA_DEV_ROUTE", route))

    @Test
    fun oneComputerIsNamedWithItsDot() {
        flags("http://10.0.2.2:9", "direct")
        lateinit var app: AppModel
        rule.runOnUiThread { app = AppModel() }
        assertEquals("only one computer", 0, app.pairings.size)
        val name = app.pairing?.title
        assertNotNull(name)
        rule.setContent {
            CompositionLocalProvider(LocalApp provides app) {
                Box(Modifier.size(340.dp, 420.dp).background(Theme.Surface.background).padding(16.dp)) { ComputerRow(app) }
            }
        }
        rule.waitForIdle()
        shot("computer-row")
        rule.onNodeWithText(name!!).assertExists("the computer isn't named")
        rule.onNodeWithContentDescription(L10n.tr(app.shownLinkDot!!.spoken), useUnmergedTree = true).assertExists("no dot after the name")
        // Its menu is the way to pair another.
        rule.onNodeWithText(name).performClick()
        rule.waitForIdle()
        shot("computer-row-menu")
        rule.onNodeWithText(L10n.tr("Add a device")).assertExists("the name opened no menu")
    }

    private fun shot(name: String) {
        val dir = File(InstrumentationRegistry.getInstrumentation().targetContext.filesDir, "lt-shots").apply { mkdirs() }
        File(dir, "$name.png").outputStream().use {
            InstrumentationRegistry.getInstrumentation().uiAutomation.takeScreenshot().compress(Bitmap.CompressFormat.PNG, 100, it)
        }
    }
}
