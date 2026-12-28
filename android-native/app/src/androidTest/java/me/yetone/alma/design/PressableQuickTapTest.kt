package me.yetone.alma.design

import android.os.SystemClock
import android.view.InputDevice
import android.view.MotionEvent
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.unit.dp
import androidx.test.core.app.ActivityScenario
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import org.junit.Assert.assertEquals
import org.junit.Test
import org.junit.runner.RunWith

/** In a list, a press is told only once the finger has rested a moment: a
 *  quicker tap has its press and its release told together. The row must not
 *  stay dimmed after it. In a real window: the Compose rule's own dispatcher
 *  starts coroutines in another order, and never showed it. */
@RunWith(AndroidJUnit4::class)
class PressableQuickTapTest {
    @Test
    fun aQuickTapInAListLeavesNothingDimmed() {
        val instrumentation = InstrumentationRegistry.getInstrumentation()
        var taps = 0
        ActivityScenario.launch(ComponentActivity::class.java).use { scenario ->
            scenario.onActivity { activity ->
                activity.setContent {
                    Box(Modifier.fillMaxSize().background(Color.White)) {
                        LazyColumn { item { Box(Modifier.pressable { taps++ }.fillMaxWidth().height(600.dp).background(Color.Black)) } }
                    }
                }
            }
            Thread.sleep(1500)
            repeat(3) { n ->
                scenario.onActivity { activity ->
                    // Both in one go, as two events of one frame come.
                    val view = activity.window.decorView
                    val at = SystemClock.uptimeMillis()
                    for ((action, time) in listOf(MotionEvent.ACTION_DOWN to at, MotionEvent.ACTION_UP to at + 20)) {
                        val event = MotionEvent.obtain(at, time, action, view.width / 2f, view.height / 3f, 0)
                        event.source = InputDevice.SOURCE_TOUCHSCREEN
                        view.dispatchTouchEvent(event)
                        event.recycle()
                    }
                }
                Thread.sleep(1500)
                val shot = instrumentation.uiAutomation.takeScreenshot()
                val pixel = Color(shot.getPixel(shot.width / 2, shot.height / 3))
                assertEquals("after tap ${n + 1}", Color.Black.toString(), pixel.toString())
            }
        }
        assertEquals(3, taps)
    }
}
