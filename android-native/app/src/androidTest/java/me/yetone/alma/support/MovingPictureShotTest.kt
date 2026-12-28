package me.yetone.alma.support

import android.content.Context
import android.graphics.Bitmap
import android.graphics.Color
import androidx.activity.ComponentActivity
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.layout.boundsInWindow
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onAllNodesWithContentDescription
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onRoot
import androidx.compose.ui.test.performTouchInput
import androidx.compose.ui.test.pinch
import androidx.test.core.app.ApplicationProvider
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import java.io.ByteArrayOutputStream
import java.io.File
import kotlinx.coroutines.runBlocking
import me.yetone.alma.agents.AgentFilePreview
import me.yetone.alma.agents.AgentFilesModel
import me.yetone.alma.chat.ImageLightboxView
import me.yetone.alma.chat.Lightbox
import me.yetone.alma.chat.LocalLightbox
import me.yetone.alma.design.LocalReduceMotion
import me.yetone.alma.design.ProvideGlass
import me.yetone.alma.networking.AlmaApi
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.relay.RelayResponseHead
import me.yetone.alma.relay.TunnelBody
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith

/** A GIF plays where it is opened (postmortem 597). */
@RunWith(AndroidJUnit4::class)
class MovingPictureShotTest {
    @get:Rule val rule = createAndroidComposeRule<ComponentActivity>()

    private class Files(val body: ByteArray) : Backend {
        override val displayName = "test"
        override val isEncrypted = false
        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse =
            HttpResponse(200, mapOf("content-type" to "image/gif"), this.body)
        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?): Pair<RelayResponseHead, TunnelBody> = error("no")
        override suspend fun socket(path: String): BackendSocket = error("no")
        override suspend fun shutdown() {}
    }

    /** Red, then blue, a fifth of a second each; [frames] of them. */
    private fun gif(w: Int, h: Int, frames: Int): ByteArray {
        val out = ByteArrayOutputStream()
        fun u16(v: Int) { out.write(v and 255); out.write(v shr 8) }
        out.write("GIF89a".toByteArray())
        u16(w); u16(h)
        out.write(byteArrayOf(0x80.toByte(), 0, 0, 0xFF.toByte(), 0, 0, 0, 0, 0xFF.toByte()))
        repeat(frames) { n ->
            out.write(byteArrayOf(0x21, 0xF9.toByte(), 4, 0, 20, 0, 0, 0, 0x2C))
            u16(0); u16(0); u16(w); u16(h)
            out.write(0)
            // Three bits a code: "forget all" before every pixel, so they stay three.
            val packed = ByteArrayOutputStream()
            var bits = 0
            var have = 0
            fun code(c: Int) {
                bits = bits or (c shl have)
                have += 3
                while (have >= 8) { packed.write(bits and 255); bits = bits ushr 8; have -= 8 }
            }
            repeat(w * h) { code(4); code(n % 2) }
            code(5)
            if (have > 0) packed.write(bits and 255)
            out.write(2)
            packed.toByteArray().toList().chunked(255).forEach { out.write(it.size); out.write(it.toByteArray()) }
            out.write(0)
        }
        out.write(0x3B)
        return out.toByteArray()
    }

    private fun middle(shot: Bitmap, name: String): Int {
        var at = Offset.Zero
        rule.runOnIdle {}
        at = rule.onNodeWithContentDescription(name).fetchSemanticsNode().layoutInfo.coordinates.boundsInWindow().center
        val c = shot.getPixel(at.x.toInt(), at.y.toInt())
        return if (Color.red(c) > 180 && Color.blue(c) < 80) 1 else if (Color.blue(c) > 180 && Color.red(c) < 80) 2 else 0
    }

    /** The colours seen in the middle of [name] over a second and a half. */
    private fun seen(name: String, save: String): Set<Int> {
        rule.waitUntil(20_000) { rule.onAllNodesWithContentDescription(name).fetchSemanticsNodes().isNotEmpty() }
        rule.waitForIdle()
        val ui = InstrumentationRegistry.getInstrumentation().uiAutomation
        val dir = ApplicationProvider.getApplicationContext<Context>().getExternalFilesDir("gif")!!
        val found = mutableSetOf<Int>()
        repeat(14) {
            Thread.sleep(110)
            rule.mainClock.advanceTimeByFrame()
            val shot = ui.takeScreenshot().copy(Bitmap.Config.ARGB_8888, false)
            val c = middle(shot, name)
            if (found.add(c)) File(dir, "$save-$c.png").outputStream().use { o -> shot.compress(Bitmap.CompressFormat.PNG, 100, o) }
        }
        return found
    }

    private fun files(still: Boolean = false, body: ByteArray) {
        val model = AgentFilesModel("p1", Files(body))
        rule.setContent {
            CompositionLocalProvider(LocalReduceMotion provides still, LocalLightbox provides Lightbox()) {
                ProvideGlass { AgentFilePreview(model, "/w/blink.gif") { _, _ -> } }
            }
        }
    }

    @Composable private fun Viewer(body: ByteArray) {
        val small = Bitmap.createBitmap(60, 40, Bitmap.Config.ARGB_8888).apply { eraseColor(Color.RED) }
        ProvideGlass { ImageLightboxView(Lightbox.Item(image = small, url = "/api/files/a.gif", urls = listOf("/api/files/a.gif")), dismiss = {}, api = AlmaApi(Files(body))) }
    }

    @Test fun aGIFPlaysInAnAgentsFiles() {
        files(body = gif(60, 40, 2))
        assertEquals(setOf(1, 2), seen("blink.gif", "files"))
    }

    @Test fun itStaysStillWhereThePhoneIsToldTo() {
        files(still = true, body = gif(60, 40, 2))
        assertEquals(setOf(1), seen("blink.gif", "still"))
    }

    @Test fun aGIFPlaysInTheViewerAndStillZooms() {
        val body = gif(60, 40, 2)
        rule.setContent { Viewer(body) }
        assertEquals(setOf(1, 2), seen("Image", "viewer"))
        fun wide() = rule.onNodeWithContentDescription("Image").fetchSemanticsNode().layoutInfo.coordinates.let { c ->
            c.localToWindow(Offset(c.size.width.toFloat(), 0f)).x - c.localToWindow(Offset.Zero).x
        }
        val before = wide()
        rule.onRoot().performTouchInput {
            pinch(center - Offset(60f, 0f), center - Offset(300f, 0f), center + Offset(60f, 0f), center + Offset(300f, 0f), 400)
        }
        rule.waitForIdle()
        assertTrue("$before -> ${wide()}", wide() > before * 1.5f)
        assertEquals("after a pinch", setOf(1, 2), seen("Image", "zoomed"))
    }

    @Test fun onlyOneThatMovesIsPlayed() = runBlocking<Unit> {
        assertNotNull(movingPicture(gif(60, 40, 2)))
        assertNull("a single frame", movingPicture(gif(60, 40, 1)))
        assertNull("cut off", movingPicture(gif(60, 40, 2).copyOf(12)))
        assertNull("too large to unpack over and over", movingPicture(gif(60, 40, 2).also { it[7] = 0x10; it[9] = 0x10 }))
    }
}
