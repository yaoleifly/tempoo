package me.yetone.alma.threads

import android.graphics.Bitmap
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.test.getUnclippedBoundsInRoot
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.longClick
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performTouchInput
import androidx.compose.ui.unit.dp
import androidx.compose.ui.test.onAllNodesWithText
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import me.yetone.alma.app.AppModel
import me.yetone.alma.app.LocalApp
import me.yetone.alma.chat.ChatThread
import me.yetone.alma.design.LocalDark
import me.yetone.alma.design.ProvideGlass
import me.yetone.alma.support.Defaults
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import java.io.File
import java.time.Instant

/** Bots stand in the order a person puts them in, from a face's menu
 *  (X: @ycyc0421). Shots in lt-shots. */
@RunWith(AndroidJUnit4::class)
class BotsOrderShotTest {
    @get:Rule val rule = createComposeRule()

    private val app = AppModel().also { it.bots.restore(JsonValue.parse(BOTS)) }

    private fun save(name: String) {
        rule.waitForIdle()
        Thread.sleep(700)
        val dir = InstrumentationRegistry.getInstrumentation().targetContext.getExternalFilesDir("lt-shots")!!
        val bmp = InstrumentationRegistry.getInstrumentation().uiAutomation.takeScreenshot()
        File(dir, "$name.png").outputStream().use { bmp.compress(Bitmap.CompressFormat.PNG, 100, it) }
    }

    private fun left(name: String) = rule.onNodeWithText(name).getUnclippedBoundsInRoot().left.value

    /** The strip keeps the order given, though Designer spoke last; the menu
     *  has the sheet, and the sheet the bots. */
    @Test fun facesInTheOrderGiven() {
        Defaults.set("home.personal", "false")
        Defaults.set("threads.layout", "recents")
        val now = Instant.now()
        fun t(id: String, title: String, ago: Long) = ChatThread.from(JsonValue.of(
            "id" to id, "title" to title, "createdAt" to now.minusSeconds(ago).toString(), "updatedAt" to now.minusSeconds(ago).toString(),
        ))!!
        app.devSeedThreads(listOf(t("dm-designer", "Designer", 60), t("c1", "Fix the iOS archive on CI", 300)), emptyList())
        var dark by mutableStateOf(false)
        rule.setContent {
            CompositionLocalProvider(LocalDark provides dark, LocalApp provides app) { ProvideGlass { ThreadsView(app) } }
        }
        save("bots-strip")
        val at = listOf("Writer", "Researcher", "Designer").map { left(it) }
        assertEquals(at.sorted(), at)
        rule.onNodeWithText("Writer").performTouchInput { longClick() }
        save("bots-menu")
        rule.onNodeWithText("Arrange Bots").performClick()
        save("bots-order")
        dark = true
        save("bots-order-dark")
        assertEquals(1, rule.onAllNodesWithText("Restore Default Order").fetchSemanticsNodes().size)
    }

    /** A row follows the finger on its grip and lands where it is let go. */
    @Test fun aRowIsDraggedToItsPlace() {
        var ids by mutableStateOf(listOf("Writer", "Researcher", "Designer"))
        rule.setContent {
            CompositionLocalProvider(LocalDark provides false, LocalApp provides app) {
                ReorderList(ids.map { it to it }) { ids = it }
            }
        }
        val row = rule.onNodeWithText("Writer")
        row.performTouchInput {
            // The grip is at the row's far end, past the name.
            down(Offset(width + 26.dp.toPx(), centerY))
            repeat(12) { moveBy(Offset(0f, 9.dp.toPx())); advanceEventTime(16) }
            up()
        }
        rule.waitForIdle()
        assertEquals(listOf("Researcher", "Designer", "Writer"), ids)
        assertTrue(rule.onNodeWithText("Writer").getUnclippedBoundsInRoot().top > rule.onNodeWithText("Designer").getUnclippedBoundsInRoot().top)
    }

    private companion object {
        val BOTS = """{"arranged":true,"bots":[
            {"id":"alma","slug":"alma","name":"Alma","enabled":true,"isDefault":true},
            {"id":"writer","slug":"writer","name":"Writer","enabled":true,"dmThreadId":"dm-writer"},
            {"id":"researcher","slug":"researcher","name":"Researcher","enabled":true},
            {"id":"designer","slug":"designer","name":"Designer","enabled":true,"dmThreadId":"dm-designer"}],"rooms":[]}"""
    }
}
