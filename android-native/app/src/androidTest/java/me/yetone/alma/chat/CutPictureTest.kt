package me.yetone.alma.chat

import android.graphics.Bitmap
import android.graphics.Canvas
import android.graphics.Color
import android.graphics.Paint
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.test.getUnclippedBoundsInRoot
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onAllNodesWithContentDescription
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.height
import androidx.compose.ui.unit.width
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import me.yetone.alma.app.AppModel
import me.yetone.alma.app.LocalApp
import me.yetone.alma.design.Theme
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.RemoteImage
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import java.io.ByteArrayOutputStream
import java.io.File

/**
 * A long picture the desktop sent as parts: one picture, its top cropped in
 * the chat; as sent when the computer can't put it together.
 */
@RunWith(AndroidJUnit4::class)
class CutPictureTest {
    @get:Rule val rule = createComposeRule()

    private fun page(height: Int): ByteArray {
        val b = Bitmap.createBitmap(1000, height, Bitmap.Config.ARGB_8888)
        val c = Canvas(b)
        c.drawColor(Color.rgb(238, 240, 246))
        val ink = Paint().apply { textSize = 60f; isAntiAlias = true; color = Color.DKGRAY }
        for (y in 90 until height step 110) c.drawText("Line ${y / 110 + 1} of a scrolled page", 60f, y.toFloat(), ink)
        return ByteArrayOutputStream().also { b.compress(Bitmap.CompressFormat.PNG, 100, it) }.toByteArray()
    }

    private inner class Computer(val joins: Boolean) : Backend {
        val asked = java.util.Collections.synchronizedList(ArrayList<String>())
        override val displayName = "test"
        override val isEncrypted = false
        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse {
            if (!path.startsWith("/api/gallery/cache/")) return HttpResponse(404, emptyMap(), ByteArray(0))
            asked += path.substringAfter("cache/")
            val joined = "/joined/" in path
            if (joined && !joins) return HttpResponse(404, emptyMap(), ByteArray(0))
            return HttpResponse(200, mapOf("content-type" to "image/png"), page(if (joined) 6000 else 1536))
        }
        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?) = throw IllegalStateException("offline")
        override suspend fun socket(path: String): BackendSocket = throw IllegalStateException("offline")
        override suspend fun shutdown() {}
    }

    private fun files(of: String) = (1..2).map {
        Part.from(JsonValue.parse("""{"type":"file","filename":"page ($it of 2).png","mediaType":"image/png","url":"http://localhost:23001/api/gallery/cache/$of$it.png"}""")!!, it)
    }

    private fun show(computer: Computer, of: String) {
        val app = AppModel()
        app.useBackendForTesting(computer, asBackend = true)
        rule.setContent {
            CompositionLocalProvider(LocalApp provides app) {
                Column(
                    Modifier.fillMaxSize().background(Theme.Surface.background).statusBarsPadding().padding(16.dp),
                    horizontalAlignment = Alignment.End, verticalArrangement = Arrangement.spacedBy(6.dp),
                ) { messagePictures(files(of)).forEach { RemoteImage(it.url, maxHeight = 220.dp, parts = it.parts) } }
            }
        }
    }

    private fun drawn(count: Int) {
        rule.waitUntil(15_000) { rule.onAllNodesWithContentDescription("Image").fetchSemanticsNodes().size == count }
        rule.waitForIdle()
    }

    private fun save(name: String) {
        val on = InstrumentationRegistry.getInstrumentation()
        Thread.sleep(500)
        File(on.targetContext.getExternalFilesDir("cut-shots")!!, "$name.png").outputStream().use {
            on.uiAutomation.takeScreenshot().compress(Bitmap.CompressFormat.PNG, 100, it)
        }
    }

    @Test fun oneCroppedPicture() {
        val computer = Computer(joins = true)
        show(computer, "a")
        drawn(1)
        val at = rule.onAllNodesWithContentDescription("Image")[0].getUnclippedBoundsInRoot()
        assertEquals(220f, at.height.value, 1f)
        assertEquals(88f, at.width.value, 1f)
        assertEquals(listOf("joined/a1.png,a2.png"), computer.asked.toList())
        save("joined")
    }

    @Test fun anOlderComputerShowsTheParts() {
        val computer = Computer(joins = false)
        show(computer, "b")
        drawn(2)
        assertEquals(listOf("joined/b1.png,b2.png", "b1.png", "b2.png"), computer.asked.sortedByDescending { it.length })
        save("parts")
    }
}
