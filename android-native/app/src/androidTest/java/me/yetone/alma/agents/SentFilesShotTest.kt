package me.yetone.alma.agents

import android.graphics.Bitmap
import android.graphics.Canvas
import android.graphics.Color
import android.graphics.Paint
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.performClick
import androidx.compose.ui.unit.dp
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.runBlocking
import me.yetone.alma.design.LocalDark
import me.yetone.alma.design.Theme
import me.yetone.alma.networking.AlmaApi
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.support.ImageCache
import me.yetone.alma.support.JsonValue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import java.io.ByteArrayOutputStream
import java.io.File
import java.time.Instant

/** A PDF and a picture an agent sent with `alma send`, under its steps, to look at by eye. */
@RunWith(AndroidJUnit4::class)
class SentFilesShotTest {
    @get:Rule val rule = createComposeRule()

    private fun chart(): ByteArray {
        val b = Bitmap.createBitmap(1200, 720, Bitmap.Config.ARGB_8888)
        val c = Canvas(b)
        c.drawColor(Color.rgb(250, 250, 247))
        val bar = Paint().apply { color = Color.rgb(64, 120, 220); isAntiAlias = true }
        listOf(0.35f, 0.6f, 0.45f, 0.8f, 0.7f, 0.95f).forEachIndexed { i, v ->
            c.drawRect(120f + i * 170f, 640f - v * 520f, 240f + i * 170f, 640f, bar)
        }
        c.drawText("Weekly active users", 120f, 90f, Paint().apply { textSize = 48f; isAntiAlias = true; color = Color.DKGRAY })
        return ByteArrayOutputStream().also { b.compress(Bitmap.CompressFormat.PNG, 100, it) }.toByteArray()
    }

    private val png = chart()

    /** Serves the picture the cache asks for; the computer isn't here. */
    private val backend = object : Backend {
        override val displayName = "test"
        override val isEncrypted = false
        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?) =
            if (path.startsWith("/api/herdr/sent?")) HttpResponse(200, mapOf("content-type" to "image/png"), png) else HttpResponse(404, emptyMap(), ByteArray(0))
        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?) = throw IllegalStateException("offline")
        override suspend fun socket(path: String): BackendSocket = throw IllegalStateException("offline")
        override suspend fun shutdown() {}
    }

    private fun bash(id: String, cmd: String, out: String = "ok") =
        HerdrChatItem(id, HerdrChatItem.Kind.Tool, null, emptyList(), HerdrToolCall(id, "Bash", cmd.take(60), mapOf("command" to JsonValue.Str(cmd)), out, emptyList(), false, true), false, time = Instant.now())

    private val items = listOf(
        HerdrChatItem("u", HerdrChatItem.Kind.User, "Export the Q3 report as a PDF and send it to me with the chart.", emptyList(), null, false, time = Instant.now()),
        bash("t1", "cd ~/work/report && pandoc report.md -o \"/Users/me/work/report/Q3 report.pdf\""),
        // Through a variable: only what the send printed names the file.
        bash("t2", "A=\$(command -v alma); \"\$A\" send file \"/Users/me/work/report/Q3 report.pdf\"; echo \"exit \$?\"",
            "✅ Sent /Users/me/work/report/Q3 report.pdf to the user: it shows in their Alma chat as a file they can open.\nCaption: Q3 results by region, with the three risks we talked about on the last page\nexit 0"),
        bash("t3", "alma send photo /Users/me/work/report/chart.png 'Weekly active users since July'"),
        bash("t4", "alma send file /Users/me/work/report/data.csv"),
        HerdrChatItem("a", HerdrChatItem.Kind.Assistant, "Sent you the report and the chart.", emptyList(), null, false, time = Instant.now()),
    )

    /** A picture and a video, each with what it is under it. */
    private val media = listOf(
        items[0],
        bash("t3", "alma send photo /Users/me/work/report/chart.png 'Weekly active users since July'"),
        bash("t5", "alma send video /Users/me/work/report/walkthrough.mp4 'The new report page from top to bottom, twelve seconds, no sound'"),
        items.last(),
    )

    @Test fun sentCards() {
        val chartURL = HerdrSent.url("p1", "/Users/me/work/report/chart.png")
        runBlocking(Dispatchers.Main) { ImageCache.image(chartURL, AlmaApi(backend)) }
        var dark by mutableStateOf(false)
        var groups by mutableStateOf(AgentChatGroup.grouping(media))
        rule.setContent {
            CompositionLocalProvider(LocalDark provides dark, LocalHerdrPaneID provides "p1") {
                Column(
                    Modifier.fillMaxSize().background(Theme.Surface.background).padding(horizontal = 16.dp, vertical = 48.dp),
                    verticalArrangement = Arrangement.spacedBy(14.dp),
                ) {
                    groups.forEach { AgentChatGroupView(it) }
                }
            }
        }
        val dir = InstrumentationRegistry.getInstrumentation().targetContext.getExternalFilesDir("sent-shots")!!
        fun save(name: String) {
            rule.waitForIdle()
            Thread.sleep(700)
            val bmp = InstrumentationRegistry.getInstrumentation().uiAutomation.takeScreenshot()
            File(dir, "$name.png").outputStream().use { bmp.compress(Bitmap.CompressFormat.PNG, 100, it) }
        }
        save("sent-media-light")
        dark = true
        save("sent-media-dark")
        dark = false
        groups = AgentChatGroup.grouping(items)
        save("sent-light")
        dark = true
        save("sent-dark")
        // No computer in this test: the tap fails, and the card says so.
        rule.onNodeWithContentDescription("Q3 report.pdf").performClick()
        save("sent-failed-dark")
    }
}
