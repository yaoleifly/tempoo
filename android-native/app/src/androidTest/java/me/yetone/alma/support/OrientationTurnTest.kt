package me.yetone.alma.support

import android.content.pm.ActivityInfo
import android.content.res.Configuration
import android.os.SystemClock
import androidx.activity.compose.setContent
import androidx.test.core.app.ActivityScenario
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import me.yetone.alma.app.AlmaActivity
import me.yetone.alma.markdown.MarkdownTableFullscreenHost
import me.yetone.alma.markdown.MarkdownTablePresenter
import me.yetone.alma.markdown.MdCache
import org.commonmark.ext.gfm.tables.TableBlock
import org.junit.Assert.assertEquals
import org.junit.Test
import org.junit.runner.RunWith

/**
 * What the window may show is asked from a thread of its own
 * (postmortem/606): the page mustn't stand still for the answer, and the last
 * thing asked is what the phone ends up with. In the real activity, on the
 * real clock.
 */
@RunWith(AndroidJUnit4::class)
class OrientationTurnTest {
    private val inst = InstrumentationRegistry.getInstrumentation()
    private val table = MdCache.doc("| a | b |\n| --- | --- |\n| 1 | 2 |").firstChild as TableBlock

    private fun main(work: () -> Unit) = inst.runOnMainSync(work)

    private fun waitFor(what: String, scenario: ActivityScenario<AlmaActivity>, orientation: Int, asked: Int) {
        var now = 0 to 0
        val end = SystemClock.uptimeMillis() + 6_000
        while (SystemClock.uptimeMillis() < end) {
            scenario.onActivity { now = it.resources.configuration.orientation to it.requestedOrientation }
            if (now == orientation to asked) break
            SystemClock.sleep(50)
        }
        // And it stays that way.
        SystemClock.sleep(800)
        scenario.onActivity { now = it.resources.configuration.orientation to it.requestedOrientation }
        assertEquals(what, orientation to asked, now)
    }

    private fun page(test: (ActivityScenario<AlmaActivity>) -> Unit) =
        ActivityScenario.launch(AlmaActivity::class.java).use { scenario ->
            scenario.onActivity { a -> a.setContent { MarkdownTableFullscreenHost() } }
            waitFor("at first", scenario, Configuration.ORIENTATION_PORTRAIT, ActivityInfo.SCREEN_ORIENTATION_USER)
            test(scenario)
        }

    @Test fun aTableTurnsThePhoneAndGivesItBack() = page { scenario ->
        repeat(2) {
            main { MarkdownTablePresenter.present(table) }
            waitFor("open", scenario, Configuration.ORIENTATION_LANDSCAPE, ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE)
            main { MarkdownTablePresenter.dismiss() }
            waitFor("closed", scenario, Configuration.ORIENTATION_PORTRAIT, ActivityInfo.SCREEN_ORIENTATION_USER)
        }
    }

    @Test fun openedAndClosedAtOnceItEndsUpright() = page { scenario ->
        repeat(5) {
            main { MarkdownTablePresenter.present(table) }
            SystemClock.sleep(40L * it)
            main { MarkdownTablePresenter.dismiss() }
            SystemClock.sleep(30)
        }
        waitFor("after the last one", scenario, Configuration.ORIENTATION_PORTRAIT, ActivityInfo.SCREEN_ORIENTATION_USER)
        main { MarkdownTablePresenter.present(table) }
        waitFor("open", scenario, Configuration.ORIENTATION_LANDSCAPE, ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE)
        main { MarkdownTablePresenter.dismiss() }
    }

    /** What the rotate button of the full-screen computer asks for (`ScreenFullView.turn`), there and back, then the page closing. */
    @Test fun theRotateButtonsAnswersHold() = page { scenario ->
        repeat(2) {
            main { OrientationLock.pin(OrientationLock.Mask.Landscape, OrientationLock.Mask.LandscapeRight) }
            // The turn itself asks once more, for either side (`configurationChanged`).
            waitFor("sideways", scenario, Configuration.ORIENTATION_LANDSCAPE, ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE)
            main { OrientationLock.pin(OrientationLock.Mask.AllButUpsideDown, OrientationLock.Mask.Portrait) }
            waitFor("upright", scenario, Configuration.ORIENTATION_PORTRAIT, ActivityInfo.SCREEN_ORIENTATION_USER)
        }
        main { OrientationLock.pin(OrientationLock.Mask.Landscape, OrientationLock.Mask.LandscapeRight) }
        waitFor("sideways again", scenario, Configuration.ORIENTATION_LANDSCAPE, ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE)
        main { OrientationLock.allow(OrientationLock.base) }
        waitFor("page closed", scenario, Configuration.ORIENTATION_PORTRAIT, ActivityInfo.SCREEN_ORIENTATION_USER)
    }

    @Test fun theLastAnswerWins() = page { scenario ->
        main {
            OrientationLock.allow(OrientationLock.Mask.Landscape)
            OrientationLock.allow(OrientationLock.base)
            OrientationLock.allow(OrientationLock.Mask.Landscape)
        }
        waitFor("sideways", scenario, Configuration.ORIENTATION_LANDSCAPE, ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE)
        main {
            OrientationLock.allow(OrientationLock.base)
            OrientationLock.pin(OrientationLock.Mask.Landscape, OrientationLock.Mask.LandscapeRight)
            OrientationLock.pin(OrientationLock.base, OrientationLock.Mask.Portrait)
        }
        SystemClock.sleep(1_000)
        main { OrientationLock.allow(OrientationLock.Mask.Portrait); OrientationLock.allow(OrientationLock.base) }
        waitFor("upright", scenario, Configuration.ORIENTATION_PORTRAIT, ActivityInfo.SCREEN_ORIENTATION_USER)
    }
}
