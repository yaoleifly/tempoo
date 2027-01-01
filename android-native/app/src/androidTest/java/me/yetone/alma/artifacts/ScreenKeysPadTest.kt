package me.yetone.alma.artifacts

import android.graphics.Bitmap
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asAndroidBitmap
import androidx.compose.ui.test.captureToImage
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onRoot
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performTouchInput
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import me.yetone.alma.app.AppModel
import me.yetone.alma.app.LocalApp
import me.yetone.alma.support.Defaults
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith

/**
 * The keys-and-trackpad panel (yzhen, by email, 2026-12-30): the phone's
 * remote screen had only a soft keyboard, and in mouse mode upright the
 * keyboard took the trackpad's room. Switched on from the keys bar, the page
 * is the picture, the computer's keys and a trackpad of its own, top to
 * bottom, and that trackpad drives the pointer: one finger moves it, a tap
 * clicks, two fingers tap a right-click and slide to scroll, a hold then a
 * slide drags (the button up when the finger lifts). The phone's keyboard,
 * from the bar, hides the panel in place; down, it is back where it was.
 */
@RunWith(AndroidJUnit4::class)
class ScreenKeysPadTest {
    @get:Rule val rule = createComposeRule()

    private val sent = mutableListOf<JsonValue>()

    private fun bounds(tag: String): Rect = rule.onNodeWithTag(tag, useUnmergedTree = true).fetchSemanticsNode().boundsInRoot

    private fun shot(name: String) {
        val dir = InstrumentationRegistry.getInstrumentation().targetContext.getExternalFilesDir("screen-keyspad-shots")!!
        val bmp = rule.onRoot().captureToImage().asAndroidBitmap()
        java.io.File(dir, "$name.png").outputStream().use { bmp.compress(Bitmap.CompressFormat.PNG, 100, it) }
    }

    /** The pointer actions sent since `from` (moves left out). */
    private fun actions(from: Int) = synchronized(sent) {
        sent.drop(from).filter { it["type"]?.string == "pointer" && it["action"]?.string != "move" }.map { it["action"]?.string }
    }

    private fun count() = synchronized(sent) { sent.size }

    @Test fun panelStacksPictureKeysAndPadAndThePadDrivesThePointer() {
        Defaults.set("screen.keysShown", true)
        Defaults.set("screen.mouseHintShown", true)
        ScreenPointerMode.showKeysPad(false)
        val app = AppModel()
        val live = ScreenLiveModel(app)
        live.debugReceive(JsonValue.of("type" to "status", "bound" to true, "width" to 1512, "height" to 982, "windows" to true, "mediaKeys" to true))
        live.debugFrame(ImageBitmap(1512, 982))
        live.debugSent = { m -> synchronized(sent) { sent += m } }
        rule.setContent {
            CompositionLocalProvider(LocalApp provides app) {
                Box(Modifier.fillMaxSize()) { ScreenFullView(live) {} }
            }
        }
        rule.waitForIdle()
        shot("before")

        // The bar's laptop button: the panel on, with mouse mode.
        rule.onNodeWithTag("screen.keysPadToggle", useUnmergedTree = true).performClick()
        rule.mainClock.advanceTimeBy(600)
        rule.waitForIdle()
        assertTrue("the panel is on", ScreenPointerMode.keysPad)
        assertTrue("mouse mode is on", ScreenPointerMode.mouse)
        ScreenPointerMode.dismissHint()
        rule.mainClock.advanceTimeBy(600)
        rule.waitForIdle()
        shot("panel")

        val room = bounds("screen.room")
        val keys = bounds("screen.panelKeys")
        val pad = bounds("screen.trackpad")
        val bar = bounds("screen.keysBar")
        val dp = rule.density.density
        assertTrue("picture above the keys: $room / $keys", room.bottom <= keys.top + 1)
        assertTrue("keys above the pad: $keys / $pad", keys.bottom <= pad.top + 1)
        assertTrue("pad above the bar: $pad / $bar", pad.bottom <= bar.top + 1)
        assertTrue("the pad has room: ${pad.height / dp}dp", pad.height / dp >= 140f - 0.5f)
        assertTrue("the picture has room: ${room.height / dp}dp", room.height / dp >= 100f - 0.5f)

        // One finger slides: the pointer moves.
        val before = live.cursor
        var n = count()
        rule.onNodeWithTag("screen.trackpad", useUnmergedTree = true).performTouchInput {
            down(center)
            for (i in 1..12) { advanceEventTime(16); moveTo(center + Offset(i * 8f * dp, i * 3f * dp)) }
            up()
        }
        rule.mainClock.advanceTimeBy(100)
        rule.waitForIdle()
        assertTrue("the pointer moved: $before → ${live.cursor}", (live.cursor - before).getDistance() > 10f)
        assertTrue("a slide clicks nothing: ${actions(n)}", actions(n).isEmpty())

        // A tap clicks.
        n = count()
        rule.onNodeWithTag("screen.trackpad", useUnmergedTree = true).performTouchInput { down(center); advanceEventTime(60); up() }
        rule.mainClock.advanceTimeBy(100)
        rule.waitForIdle()
        assertEquals(listOf("click"), actions(n))

        // Two fingers tap: a right-click.
        n = count()
        rule.onNodeWithTag("screen.trackpad", useUnmergedTree = true).performTouchInput {
            down(0, center - Offset(30f * dp, 0f))
            down(1, center + Offset(30f * dp, 0f))
            advanceEventTime(60)
            up(1)
            up(0)
        }
        rule.mainClock.advanceTimeBy(100)
        rule.waitForIdle()
        assertEquals(listOf("right"), actions(n))

        // Two fingers slide: a scroll, no click.
        n = count()
        rule.onNodeWithTag("screen.trackpad", useUnmergedTree = true).performTouchInput {
            val a = center - Offset(30f * dp, 0f)
            val b = center + Offset(30f * dp, 0f)
            down(0, a)
            down(1, b)
            for (i in 1..12) {
                advanceEventTime(16)
                moveTo(0, a + Offset(0f, i * 6f * dp))
                moveTo(1, b + Offset(0f, i * 6f * dp))
            }
            up(1)
            up(0)
        }
        rule.mainClock.advanceTimeBy(100)
        rule.waitForIdle()
        val scrolls = synchronized(sent) { sent.drop(n).count { it["type"]?.string == "scroll" } }
        assertTrue("two fingers scroll", scrolls > 0)
        assertTrue("a scroll clicks nothing: ${actions(n)}", actions(n).isEmpty())
        live.stopGlide()

        // Hold, then slide: a drag, the button up when the finger lifts.
        n = count()
        val dragFrom = live.cursor
        rule.onNodeWithTag("screen.trackpad", useUnmergedTree = true).performTouchInput {
            down(center)
            advanceEventTime(600)
            for (i in 1..12) { advanceEventTime(16); moveTo(center + Offset(i * 6f * dp, 0f)) }
            up()
        }
        rule.mainClock.advanceTimeBy(100)
        rule.waitForIdle()
        assertEquals(listOf("down", "up"), actions(n))
        assertTrue("the drag moved the pointer", (live.cursor - dragFrom).getDistance() > 10f)

        // A key of the panel's keyboard goes to the computer.
        n = count()
        rule.onNodeWithTag("screen.panelKeys", useUnmergedTree = true).performTouchInput {
            val at = Offset(width * 0.3f, height * 0.3f)
            down(at)
            advanceEventTime(60)
            up()
        }
        rule.mainClock.advanceTimeBy(100)
        rule.waitForIdle()
        assertTrue("a key went out", synchronized(sent) { sent.drop(n).any { it["type"]?.string == "key" } })

        // The phone's keyboard up from the bar: the keys go, the pad moves
        // into their place above the keys bar, the picture where it was;
        // down again, the panel is back in place.
        val keysTop = bounds("screen.panelKeys").top
        rule.runOnIdle { live.setKeyboard(true) }
        rule.mainClock.advanceTimeBy(600)
        rule.waitForIdle()
        assertTrue("the computer's keys go under the phone's keyboard",
            rule.onAllNodes(androidx.compose.ui.test.hasTestTag("screen.panelKeys"), useUnmergedTree = true).fetchSemanticsNodes().isEmpty())
        val padUp = bounds("screen.trackpad")
        val barUp = bounds("screen.keysBar")
        assertEquals("the pad takes the keys' place", keysTop, padUp.top, 1f)
        assertTrue("the pad stays above the keys bar: $padUp, bar $barUp", padUp.bottom <= barUp.top + 1f)
        assertTrue("a pad, not a sliver: ${padUp.height / dp}dp", padUp.height / dp >= ScreenPictureArea.TYPING_MIN_PAD - 1f)
        val roomUp = bounds("screen.room")
        assertEquals("the picture keeps its place", room.top, roomUp.top, 1f)
        assertEquals("the picture keeps its size", room.height, roomUp.height, 1f)
        shot("typing")
        // The pad still moves the pointer over the keyboard.
        val c0 = live.cursor
        val n2 = count()
        rule.onNodeWithTag("screen.trackpad", useUnmergedTree = true).performTouchInput {
            down(Offset(width * 0.3f, height * 0.5f))
            repeat(8) { moveBy(Offset(12f, 0f)); advanceEventTime(16) }
            up()
        }
        rule.waitForIdle()
        assertTrue("the pad moves the pointer while typing: $c0 → ${live.cursor}", (live.cursor - c0).getDistance() > 10f)
        assertEquals("a slide clicks nothing", emptyList<String>(), actions(n2))
        rule.runOnIdle { live.setKeyboard(false) }
        rule.mainClock.advanceTimeBy(600)
        rule.waitForIdle()
        val padBack = bounds("screen.trackpad")
        assertEquals("the pad comes back in place", pad.top, padBack.top, 1f)
        assertEquals("the pad comes back its size", pad.height, padBack.height, 1f)

        // The button again: the panel off, the old layout back.
        rule.onNodeWithTag("screen.keysPadToggle", useUnmergedTree = true).performClick()
        rule.mainClock.advanceTimeBy(600)
        rule.waitForIdle()
        assertTrue("the panel is off", !ScreenPointerMode.keysPad)
        assertTrue("the panel's keys are gone",
            rule.onAllNodes(androidx.compose.ui.test.hasTestTag("screen.panelKeys"), useUnmergedTree = true).fetchSemanticsNodes().isEmpty())
        shot("off")
        Defaults.set("screen.keysShown", false)
    }
}
