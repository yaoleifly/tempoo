package me.yetone.alma.design

import android.view.ViewTreeObserver
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.mutableStateOf
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import androidx.test.core.app.ActivityScenario
import androidx.test.ext.junit.runners.AndroidJUnit4
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import java.util.concurrent.atomic.AtomicInteger

/** A title too long for its capsule makes two laps and then the window draws
 *  nothing; it runs again when its page comes back (postmortem 535). In a
 *  real window: a Compose rule holds endless motion still. */
@RunWith(AndroidJUnit4::class)
class TitleRestTest {
    private val draws = AtomicInteger()

    private fun drawn(ms: Long): Int { draws.set(0); Thread.sleep(ms); return draws.get() }

    /** Waits for a second without a frame. */
    private fun rests(within: Long): Boolean {
        val end = System.currentTimeMillis() + within
        while (System.currentTimeMillis() < end) if (drawn(2500) == 0) return true
        return false
    }

    @Test fun aLongTitleRestsAfterTwoLaps() {
        val shown = mutableStateOf(true)
        val title = mutableStateOf("A longer title")
        ActivityScenario.launch(ComponentActivity::class.java).use { s ->
            s.onActivity { a ->
                a.setContent {
                    CompositionLocalProvider(LocalLayerActive provides shown.value) {
                        Box(Modifier.fillMaxSize(), Alignment.Center) { TitleCapsule(title.value, 90.dp, marquee = true) {} }
                    }
                }
                a.window.decorView.viewTreeObserver.addOnDrawListener(ViewTreeObserver.OnDrawListener { draws.incrementAndGet() })
            }
            Thread.sleep(2200)
            assertTrue("it doesn't run", drawn(1000) > 20)
            assertTrue("it never rests", rests(25_000))
            assertEquals("resting, the window still draws", 0, drawn(3000))

            title.value = "Another long title"
            Thread.sleep(2200)
            assertTrue("another title doesn't run", drawn(1000) > 20)
            shown.value = false
            Thread.sleep(300)
            assertEquals("covered, it still runs", 0, drawn(2500))
            shown.value = true
            Thread.sleep(2200)
            assertTrue("back on top it doesn't run", drawn(1000) > 20)
        }
    }
}
