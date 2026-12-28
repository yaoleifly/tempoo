package me.yetone.alma.threads

import android.graphics.Bitmap
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.hasAnyDescendant
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.isRoot
import androidx.compose.ui.test.onFirst
import androidx.compose.ui.test.getUnclippedBoundsInRoot
import androidx.compose.ui.test.performTouchInput
import androidx.compose.ui.test.swipeUp
import androidx.compose.ui.unit.dp
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import me.yetone.alma.app.AppModel
import me.yetone.alma.app.LocalApp
import me.yetone.alma.chat.Workspace
import me.yetone.alma.design.LocalDark
import me.yetone.alma.design.ProvideGlass
import me.yetone.alma.design.Theme
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import java.io.File

/** The projects' order sheet with more projects than a screen holds (postmortem 702). */
@RunWith(AndroidJUnit4::class)
class ProjectOrderTest {
    @get:Rule val rule = createComposeRule()

    private fun save(name: String) {
        rule.waitForIdle()
        Thread.sleep(500)
        val dir = InstrumentationRegistry.getInstrumentation().targetContext.getExternalFilesDir("order-shots")!!
        val bmp = InstrumentationRegistry.getInstrumentation().uiAutomation.takeScreenshot()
        File(dir, "$name.png").outputStream().use { bmp.compress(Bitmap.CompressFormat.PNG, 100, it) }
    }

    /** The root the list is in: a glass bar brings one of its own. */
    private fun page() = rule.onAllNodes(isRoot() and hasAnyDescendant(hasText("project-", substring = true))).onFirst()

    private fun name(i: Int) = "project-%03d".format(i)

    private fun seeded(n: Int) = AppModel().also { app ->
        app.devSeedThreads(emptyList(), List(n) {
            Workspace(name(it), name(it), "/tmp/${name(it)}", isTemporary = false, isSession = false, isWorktree = false, parentWorkspaceId = null, threadCount = 1)
        })
    }

    /** Its looks: at the top, with a row in hand, and at the end. */
    @Test fun looks() {
        val app = seeded(24)
        var dark by mutableStateOf(false)
        rule.setContent {
            CompositionLocalProvider(LocalDark provides dark, LocalApp provides app) {
                ProvideGlass { Box(Modifier.fillMaxSize().background(Theme.Surface.background)) { ProjectOrderView(app) {} } }
            }
        }
        for (d in listOf(false, true)) {
            dark = d
            val mode = if (d) "dark" else "light"
            save("order-top-$mode")
            val row = rule.onNodeWithText(name(1))
            row.performTouchInput {
                down(Offset(width + 26.dp.toPx(), centerY))
                repeat(15) { moveBy(Offset(0f, 9.dp.toPx())); advanceEventTime(16) }
            }
            save("order-hand-$mode")
            row.performTouchInput { cancel() }
            save("order-back-$mode")
        }
        rule.onNodeWithText(name(3)).performTouchInput { repeat(1) { swipeUp(startY = 0f, endY = -4000f, durationMillis = 120) } }
        repeat(3) { rule.waitForIdle(); page().performTouchInput { swipeUp(startY = height * 0.9f, endY = height * 0.6f, durationMillis = 60) } }
        save("order-end-dark"); dark = false; save("order-end-light")
    }

    /** Held at the lower end the list moves on, and the row lands among projects that weren't there to see. */
    @Test fun aRowHeldAtTheEndGoesFurther() {
        val app = seeded(420)
        rule.setContent {
            CompositionLocalProvider(LocalDark provides false, LocalApp provides app) {
                ProvideGlass { Box(Modifier.fillMaxSize()) { ProjectOrderView(app) {} } }
            }
        }
        rule.waitForIdle()
        val screen = page().getUnclippedBoundsInRoot()
        val row = rule.onNodeWithText(name(1))
        val from = row.getUnclippedBoundsInRoot()
        rule.mainClock.autoAdvance = false
        row.performTouchInput {
            down(Offset(width + 26.dp.toPx(), centerY))
            repeat(10) { moveBy(Offset(0f, (screen.bottom - from.top - 60.dp).toPx() / 10)); advanceEventTime(16) }
        }
        rule.mainClock.advanceTimeBy(3_000)
        page().performTouchInput { up() }
        rule.mainClock.autoAdvance = true
        rule.waitForIdle()
        val order = app.phoneProjectOrder!!
        assertEquals((0 until 420).map(::name), order.sorted())
        val at = order.indexOf(name(1))
        assertTrue("landed at $at", at > 25)
        assertEquals((0 until 420).map(::name) - name(1), order - name(1))
        // And there it is to see.
        save("order-far-light")
        val there = rule.onNodeWithText(name(1)).getUnclippedBoundsInRoot()
        assertTrue("it is at $there of $screen", there.bottom <= screen.bottom)
        // Where it was let go: the list hasn't slipped by the row taken out above.
        val let = screen.bottom - 60.dp
        assertTrue("let go at $let, it is at $there", there.top - let in (-36).dp..36.dp)
    }
}
