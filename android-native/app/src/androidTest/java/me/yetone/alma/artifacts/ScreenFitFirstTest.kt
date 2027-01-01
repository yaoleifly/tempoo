package me.yetone.alma.artifacts

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.test.ext.junit.runners.AndroidJUnit4
import me.yetone.alma.app.AppModel
import me.yetone.alma.app.LocalApp
import me.yetone.alma.support.Defaults
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith

/**
 * Fit to phone screen on a first connect (nothing remembered for this
 * window): the full page works out its stage's room before the first
 * picture, so the first socket asks `?fit=` with it and the Mac makes the
 * phone's display before sending any picture. Before, the ask waited for
 * the stage, and the Mac's own landscape screen showed for about 2 s (HQ
 * log, 2026-12-11). The room told before must be the one the stage tells
 * once the picture is there, or the display is made twice.
 */
@RunWith(AndroidJUnit4::class)
class ScreenFitFirstTest {
    @get:Rule val rule = createComposeRule()

    @Test fun firstSocketAsksWithTheRoomTheStageWillTell() {
        Defaults.remove(ScreenFitPhone.CANVAS_KEY)
        ScreenFitPhone.set(true)
        val app = AppModel()
        val live = ScreenLiveModel(app)
        if (ScreenPointerMode.mouse) ScreenPointerMode.toggle(live)
        assertNull("nothing remembered", live.fitQuery())
        rule.setContent {
            CompositionLocalProvider(LocalApp provides app) {
                Box(Modifier.fillMaxSize()) { ScreenFullView(live) {} }
            }
        }
        rule.waitForIdle()
        val before = live.fitQuery()
        assertNotNull("the page's room, before any picture", before)

        live.debugReceive(JsonValue.of("type" to "status", "bound" to true, "width" to 1512, "height" to 982, "windows" to true, "phoneDisplay" to true))
        live.debugFrame(ImageBitmap(1512, 982))
        rule.mainClock.advanceTimeBy(600)
        rule.waitForIdle()
        android.util.Log.i("Alma", "screen fit first test: asked $before, the stage told ${live.fitQuery()} (${Defaults.string(ScreenFitPhone.CANVAS_KEY)})")
        assertEquals("the stage tells the room asked with", before, live.fitQuery())
        assertNotNull("the stage told", Defaults.string(ScreenFitPhone.CANVAS_KEY))
    }
}
