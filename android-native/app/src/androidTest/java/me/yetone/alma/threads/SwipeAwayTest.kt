package me.yetone.alma.threads

import android.os.SystemClock
import android.view.MotionEvent
import androidx.activity.ComponentActivity
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onFirst
import androidx.compose.ui.test.performClick
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import me.yetone.alma.app.AppModel
import me.yetone.alma.app.LocalApp
import me.yetone.alma.chat.ChatThread
import me.yetone.alma.design.LocalDark
import me.yetone.alma.design.ProvideGlass
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.support.Defaults
import me.yetone.alma.support.JsonValue
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import java.io.File
import java.time.Instant
import java.util.concurrent.CopyOnWriteArrayList

/** A chat swiped past half goes when the finger lifts, and Undo has it back
 *  (Discord: ɴᴇᴋᴏ): with the system's own touches, not the test's. */
@RunWith(AndroidJUnit4::class)
class SwipeAwayTest {
    @get:Rule val rule = createAndroidComposeRule<ComponentActivity>()

    private val now = Instant.now()
    private val asked = CopyOnWriteArrayList<String>()

    private inner class Mac : Backend {
        override val displayName = "test"
        override val isEncrypted = false
        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse {
            asked += "$method $path"
            return HttpResponse(200, emptyMap(), "{}".toByteArray())
        }
        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?) = throw IllegalStateException("offline")
        override suspend fun socket(path: String): BackendSocket = throw IllegalStateException("offline")
        override suspend fun shutdown() {}
    }

    private fun chat(i: Int) = ChatThread.from(JsonValue.of(
        "id" to "t$i", "title" to "Chat $i",
        "createdAt" to now.minusSeconds(90_000).toString(), "updatedAt" to now.minusSeconds((i + 1) * 60L).toString(),
        "metadata" to emptyMap<String, Any?>(),
    ))!!

    private val input = InstrumentationRegistry.getInstrumentation()
    private var downAt = 0L

    private fun touch(action: Int, x: Float, y: Float) {
        val e = MotionEvent.obtain(downAt, SystemClock.uptimeMillis(), action, x, y, 0)
        e.source = android.view.InputDevice.SOURCE_TOUCHSCREEN
        input.uiAutomation.injectInputEvent(e, true)
        e.recycle()
    }

    /** From (x, y) by each of [legs], 16 ms a step; held for [hold] before the lift. */
    private fun finger(x: Float, y: Float, vararg legs: Pair<Float, Float>, hold: Long = 120, held: () -> Unit = {}) {
        downAt = SystemClock.uptimeMillis()
        touch(MotionEvent.ACTION_DOWN, x, y)
        var cx = x
        var cy = y
        for ((dx, dy) in legs) {
            repeat(15) { i ->
                Thread.sleep(16)
                touch(MotionEvent.ACTION_MOVE, cx + dx * (i + 1) / 15, cy + dy * (i + 1) / 15)
                // The rule's own clock: without this nothing is composed while the finger is down.
                rule.mainClock.advanceTimeByFrame()
            }
            cx += dx
            cy += dy
        }
        Thread.sleep(hold)
        repeat(20) { rule.mainClock.advanceTimeByFrame() }
        held()
        touch(MotionEvent.ACTION_UP, cx, cy)
    }

    private fun shown(title: String) = rule.onAllNodesWithText(title).fetchSemanticsNodes().isNotEmpty()

    /** The middle of a row on the screen. */
    private fun place(title: String): Pair<Float, Float> {
        val b = rule.onAllNodesWithText(title).onFirst().fetchSemanticsNode().boundsInWindow
        return rule.activity.window.decorView.width.toFloat() to b.center.y
    }

    private fun shot(name: String) {
        Thread.sleep(60)
        val dir = File(input.targetContext.getExternalFilesDir(null), "composer-shots").apply { mkdirs() }
        File(dir, "$name.png").outputStream().use { input.uiAutomation.takeScreenshot().compress(android.graphics.Bitmap.CompressFormat.PNG, 100, it) }
    }

    private fun open(dark: Boolean = false): AppModel {
        Defaults.set("home.personal", "false")
        Defaults.set("threads.layout", "recents")
        val app = AppModel()
        app.useBackendForTesting(Mac())
        app.devSeedThreads((0 until 30).map(::chat), emptyList())
        rule.setContent {
            CompositionLocalProvider(LocalDark provides dark, LocalApp provides app) { ProvideGlass { ThreadsView(app) } }
        }
        rule.waitUntil(8_000) { shown("Chat 3") }
        Thread.sleep(500)
        return app
    }

    private fun deletes() = asked.filter { it.startsWith("DELETE") }

    @After fun clean() {
        Defaults.remove("home.personal")
        Defaults.remove("threads.layout")
    }

    @Test fun pastHalfGoesWhenTheFingerLifts() {
        open()
        val (w, y) = place("Chat 3")
        finger(w * 0.88f, y, -w * 0.4f to 0f) { shot("swipe-short") }
        rule.waitForIdle()
        assertTrue("a short swipe leaves the buttons", shown("Chat 3") && deletes().isEmpty())
        shot("swipe-open")
        // Swiped back it closes, and doesn't open the other side.
        finger(w * 0.3f, y, w * 0.45f to 0f)
        rule.waitForIdle()
        shot("swipe-closed")
        Thread.sleep(500)
        finger(w * 0.88f, y, -w * 0.62f to 0f) { shot("swipe-armed") }
        rule.waitUntil(3_000) { shown("Chat deleted") }
        rule.waitUntil(3_000) { !shown("Chat 3") }
        Thread.sleep(500)
        shot("swipe-undo")
        assertTrue("asked too early: $asked", deletes().isEmpty())
        rule.waitUntil(8_000) { deletes().isNotEmpty() }
        assertEquals(listOf("DELETE /api/threads/t3"), deletes())
        rule.waitUntil(3_000) { !shown("Chat deleted") }
        assertFalse(shown("Chat 3"))
    }

    @Test fun undoHasItBack() {
        open(dark = true)
        val (w, y) = place("Chat 4")
        finger(w * 0.88f, y, -w * 0.62f to 0f) { shot("swipe-armed-dark") }
        rule.waitUntil(3_000) { shown("Chat deleted") && !shown("Chat 4") }
        shot("swipe-undo-dark")
        rule.onAllNodesWithText("Undo").onFirst().performClick()
        rule.waitUntil(3_000) { shown("Chat 4") }
        Thread.sleep(4_500)
        assertTrue(shown("Chat 4"))
        assertEquals(emptyList<String>(), deletes())
        assertEquals("the row is where it was", y, place("Chat 4").second, 2f)
    }

    @Test fun slidBackItIsCalledOff() {
        open()
        val (w, y) = place("Chat 5")
        finger(w * 0.88f, y, -w * 0.62f to 0f, w * 0.58f to 0f)
        rule.waitForIdle()
        Thread.sleep(900)
        assertTrue(shown("Chat 5"))
        assertFalse(shown("Chat deleted"))
        assertEquals(emptyList<String>(), deletes())
    }

    /** What had it switched off (Discord: SleepyJoe). */
    @Test fun aSlantedScrollDeletesNothing() {
        open()
        val (w, y) = place("Chat 8")
        finger(w * 0.88f, y, -w * 0.6f to -w * 0.45f)
        finger(w * 0.88f, y, -w * 0.05f to -w * 0.25f, -w * 0.6f to 0f)
        rule.waitForIdle()
        Thread.sleep(900)
        assertFalse(shown("Chat deleted"))
        assertEquals(emptyList<String>(), deletes())
    }

    @Test fun theOtherWayStars() {
        val app = open()
        val (w, y) = place("Chat 6")
        finger(w * 0.14f, y, w * 0.62f to 0f) { shot("swipe-star") }
        rule.waitUntil(3_000) { asked.any { "t6" in it && !it.startsWith("DELETE") } }
        assertTrue(shown("Chat 6"))
        assertFalse(shown("Chat deleted"))
        assertTrue(app.threads.any { it.id == "t6" })
    }
}
