package me.yetone.alma.artifacts

import android.content.pm.ActivityInfo
import android.graphics.Color
import androidx.activity.ComponentActivity
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.mutableStateOf
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.ui.layout.layout
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.unit.Constraints
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.webrtc.JavaI420Buffer
import org.webrtc.VideoFrame
import java.util.concurrent.atomic.AtomicInteger

/** The computer's picture magnified on the phone stays there: a grey video
 *  over red, pinched up to 4× while its frames grow with it, is grey in
 *  every screenshot (Discord: fan). */
@RunWith(AndroidJUnit4::class)
class VideoSurfaceZoomTest {
    @get:Rule val rule = createAndroidComposeRule<ComponentActivity>()

    private val source by lazy { WebRtcEnv.factory.createVideoSource(false) }
    private val track by lazy { WebRtcEnv.factory.createVideoTrack("t", source) }
    @Volatile private var size = 1920 to 1080
    @Volatile private var going = true
    private val sent = AtomicInteger()

    /** A grey picture that gets a little lighter and darker. */
    private fun feed() = Thread {
        source.capturerObserver.onCapturerStarted(true)
        while (going) {
            val (w, h) = size
            val b = JavaI420Buffer.allocate(w, h)
            val y = (150 + sent.get() % 40).toByte()
            for ((plane, v) in listOf(b.dataY to y, b.dataU to 128.toByte(), b.dataV to 128.toByte())) {
                plane.put(ByteArray(plane.remaining()) { v })
            }
            val f = VideoFrame(b, 0, System.nanoTime())
            source.capturerObserver.onFrameCaptured(f)
            f.release()
            sent.incrementAndGet()
            Thread.sleep(33)
        }
    }.apply { start() }

    @Test fun upright() = zoomed(false)
    @Test fun sideways() = zoomed(true)

    private fun zoomed(wide: Boolean) {
        val ui = InstrumentationRegistry.getInstrumentation().uiAutomation
        if (wide) {
            rule.activity.requestedOrientation = ActivityInfo.SCREEN_ORIENTATION_LANDSCAPE
            Thread.sleep(3000)
        }
        val zoom = mutableStateOf(1f)
        rule.setContent {
            Box(Modifier.fillMaxSize().background(androidx.compose.ui.graphics.Color.Red).clipToBounds()) {
                Box(Modifier.layout { m, c ->
                    val w = (c.maxWidth * zoom.value).toInt()
                    val h = w * 1080 / 1920
                    val p = m.measure(Constraints.fixed(w, h))
                    layout(c.maxWidth, c.maxHeight) { p.place((c.maxWidth - w) / 2, (c.maxHeight - h) / 2) }
                }) { RTCVideoSurface(track, {}, Modifier.fillMaxSize()) }
            }
        }
        val t = feed()
        rule.waitUntil(10_000) { sent.get() > 20 }
        try {
            for (z in listOf(1f, 1.5f, 2f, 3f, 4f)) {
                val from = zoom.value
                for (i in 1..12) { rule.runOnUiThread { zoom.value = from + (z - from) * i / 12 }; Thread.sleep(16) }
                // What the computer answers the new view with: more pixels.
                size = (1920 * z).toInt().coerceAtMost(3840) to (1080 * z).toInt().coerceAtMost(2160)
                var shots = 0
                val bad = mutableListOf<String>()
                val was = sent.get()
                val until = System.currentTimeMillis() + 4000
                while (System.currentTimeMillis() < until) {
                    val s = ui.takeScreenshot() ?: continue
                    shots++
                    // Three places well inside the picture, a tenth of it
                    // (and at most the screen) apart.
                    val reach = (minOf(s.width * z * 1080 / 1920, s.height.toFloat()) * 0.35f).toInt()
                    for (dy in listOf(-reach, 0, reach)) {
                        val c = s.getPixel(s.width / 2 + dy / 2, s.height / 2 + dy)
                        if (Color.red(c) !in 120..235 || Color.green(c) !in 120..235) bad += "${Integer.toHexString(c)}@$dy"
                    }
                    s.recycle()
                }
                android.util.Log.i("ZOOMTEST", "wide=$wide zoom=$z shots=$shots bad=${bad.size} ${bad.take(3)} fed=${sent.get() - was}")
                assertTrue("only $shots screenshots at $z×", shots > 20)
                assertEquals("at $z×: ${bad.take(6)}", 0, bad.size)
            }
        } finally {
            going = false
            t.join()
        }
    }
}
