package me.yetone.alma.personal

import android.graphics.Bitmap
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.getUnclippedBoundsInRoot
import androidx.compose.ui.test.hasScrollToIndexAction
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onFirst
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.onRoot
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performTouchInput
import androidx.compose.ui.test.swipeDown
import androidx.compose.ui.test.swipeUp
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import me.yetone.alma.app.AppModel
import me.yetone.alma.app.LocalApp
import me.yetone.alma.design.LocalDark
import me.yetone.alma.design.ProvideGlass
import me.yetone.alma.design.Theme
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import java.io.File

/** A room's goal with more tasks than the screen holds (#627). */
@RunWith(AndroidJUnit4::class)
class GoalPanelTest {
    @get:Rule val rule = createComposeRule()

    private fun save(name: String) {
        rule.waitForIdle()
        Thread.sleep(400)
        val dir = InstrumentationRegistry.getInstrumentation().targetContext.getExternalFilesDir("goal-shots")!!
        val bmp = InstrumentationRegistry.getInstrumentation().uiAutomation.takeScreenshot()
        File(dir, "$name.png").outputStream().use { bmp.compress(Bitmap.CompressFormat.PNG, 100, it) }
    }

    private fun room(tasks: Int) = BotRoom.from(
        JsonValue.parse(
            """{"threadId":"r","title":"Room","mode":"group","members":[
              {"botId":"a","slug":"ann","name":"Ann","color":"#3b82f6"},{"botId":"b","slug":"ben","name":"Ben","color":"#10b981"}],
              "goal":{"id":"g","roomThreadId":"r","title":"Ship the new list","objective":"Every page keeps up with the finger","status":"executing",
              "decisions":[{"text":"One list for both pages","byBotId":"a","at":""}],
              "tasks":[${(1..tasks).joinToString(",") { """{"id":"t$it","goalId":"g","title":"Task number $it","ownerBotId":"a","status":"${if (it < tasks / 4) "done" else "todo"}"}""" }}]}}""",
        )!!,
    )!!

    @Test fun aLongGoalScrollsToItsLastTaskAndBack() {
        val app = AppModel()
        var shown by mutableStateOf(room(98))
        var dark by mutableStateOf(false)
        rule.setContent {
            CompositionLocalProvider(LocalDark provides dark, LocalApp provides app) {
                ProvideGlass { Box(Modifier.fillMaxSize().background(Theme.Surface.background).statusBarsPadding()) { BotRoomBannerView(app, shown) } }
            }
        }
        rule.onNodeWithText("Ship the new list", substring = true).performClick()
        rule.waitForIdle()
        save("goal-top")
        // Only what is in sight is made, and the buttons under it are on the screen.
        assertEquals(0, rule.onAllNodesWithText("Task number 98").fetchSemanticsNodes().size)
        rule.onNodeWithText("+ Task").assertIsDisplayed()

        val list = rule.onNode(hasScrollToIndexAction())
        repeat(12) { list.performTouchInput { swipeUp(durationMillis = 120) }; rule.waitForIdle() }
        save("goal-end")
        val last = rule.onNodeWithText("Task number 98")
        last.assertIsDisplayed()
        val button = rule.onNodeWithText("+ Task").getUnclippedBoundsInRoot()
        assertTrue("the last task is above the buttons", last.getUnclippedBoundsInRoot().bottom <= button.top)

        repeat(12) { list.performTouchInput { swipeDown(durationMillis = 120) }; rule.waitForIdle() }
        rule.onNodeWithText("Task number 1").assertIsDisplayed()

        dark = true
        save("goal-dark")
        // A short goal is as tall as its tasks.
        shown = room(3)
        save("goal-short-dark")
        dark = false
        save("goal-short")
    }
}
