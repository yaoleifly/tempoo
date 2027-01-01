package me.yetone.alma.agents

import android.app.NotificationManager
import android.content.Context
import android.content.Intent
import android.graphics.Bitmap
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import androidx.activity.compose.setContent
import androidx.test.core.app.ActivityScenario
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import me.yetone.alma.app.AlmaActivity
import me.yetone.alma.design.Theme
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.relay.RelayResponseHead
import me.yetone.alma.relay.TunnelBody
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import java.io.File
import java.io.IOException
import java.util.concurrent.CopyOnWriteArrayList

/** A file an agent sent, on a real phone: the chat goes away, the app goes
 *  away and the link drops while it comes, and it is whole all the same. */
@RunWith(AndroidJUnit4::class)
class SentDownloadPhoneTest {
    private val all = ByteArray(6_000_000) { (it * 31 + it / 977).toByte() }
    private val asked = CopyOnWriteArrayList<Map<String, String>>()

    /** 200 KB a second; the first answer breaks off at 1.4 MB. */
    private val computer = object : Backend {
        override val displayName = "test"
        override val isEncrypted = false
        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?) = HttpResponse(404, emptyMap(), ByteArray(0))
        override suspend fun socket(path: String): BackendSocket = throw IOException("offline")
        override suspend fun shutdown() {}
        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?): Pair<RelayResponseHead, TunnelBody> {
            asked += headers
            val first = asked.size == 1
            val stamp = "Mon, 28 Dec 2026 10:00:00 GMT"
            if (headers["If-Modified-Since"] == stamp) return RelayResponseHead(304, mapOf("Last-Modified" to stamp)) to TunnelBody(Channel<ByteArray>().also { it.close() }) {}
            val from = headers["Range"]?.takeIf { headers["If-Range"] == stamp }?.removePrefix("bytes=")?.removeSuffix("-")?.toInt()
            val ch = Channel<ByteArray>(Channel.UNLIMITED)
            CoroutineScope(Dispatchers.IO).launch {
                var i = from ?: 0
                while (i < all.size) {
                    if (first && i >= 1_400_000) { ch.close(IOException("dropped")); return@launch }
                    val n = minOf(20_000, all.size - i)
                    ch.send(all.copyOfRange(i, i + n))
                    i += n
                    delay(100)
                }
                ch.close()
            }
            val h = mapOf("Last-Modified" to stamp, "Content-Length" to "${all.size - (from ?: 0)}")
            return RelayResponseHead(if (from == null) 200 else 206, if (from == null) h else h + ("Content-Range" to "bytes $from-${all.size - 1}/${all.size}")) to TunnelBody(ch) {}
        }
    }

    @Test fun comesWholeWithTheAppAway() {
        val ins = InstrumentationRegistry.getInstrumentation()
        val app = ins.targetContext.applicationContext
        File(app.cacheDir, "share/sent").deleteRecursively()
        if (android.os.Build.VERSION.SDK_INT >= 33) ins.uiAutomation.grantRuntimePermission(app.packageName, android.Manifest.permission.POST_NOTIFICATIONS)
        val dir = app.getExternalFilesDir("lt-shots")!!
        fun save(name: String) {
            val bmp = ins.uiAutomation.takeScreenshot()
            File(dir, "$name.png").outputStream().use { bmp.compress(Bitmap.CompressFormat.PNG, 100, it) }
        }
        val nm = app.getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
        fun told() = nm.activeNotifications.firstOrNull { it.id == 7303 }?.notification?.extras?.getCharSequence("android.text")?.toString()

        val route = HerdrSent.url("p1", "/Users/me/app/app-release.apk")
        val item: SentDownload
        ActivityScenario.launch<AlmaActivity>(Intent(app, AlmaActivity::class.java)).use { page ->
            page.onActivity { a ->
                a.setContent {
                    CompositionLocalProvider(LocalHerdrPaneID provides "p1") {
                        Column(Modifier.fillMaxSize().background(Theme.Surface.background).padding(16.dp, 72.dp), Arrangement.spacedBy(14.dp)) {
                            SentFileCard(route, "/Users/me/app/app-release.apk")
                            SentFileCard(HerdrSent.url("p1", "/Users/me/app/notes.pdf"), "/Users/me/app/notes.pdf")
                        }
                    }
                }
            }
            var it: SentDownload? = null
            ins.runOnMainSync { it = SentDownloads.start(app, SentDownloads.key(null, route), "app-release.apk", route) { computer } }
            item = it!!
            Thread.sleep(2_500)
            save("dl-running")
            assertEquals(SentDownload.Phase.Running, item.phase)
            ins.uiAutomation.performGlobalAction(android.accessibilityservice.AccessibilityService.GLOBAL_ACTION_HOME)
            // Android 12 and later hold it back for ten seconds: a short file never shows one.
            val shown = System.currentTimeMillis() + 16_000
            while (told() == null && System.currentTimeMillis() < shown) Thread.sleep(200)
            assertTrue("notification: ${told()}", told().orEmpty().contains("/"))
            ins.uiAutomation.performGlobalAction(android.accessibilityservice.AccessibilityService.GLOBAL_ACTION_NOTIFICATIONS)
            Thread.sleep(1_500)
            save("dl-notification")
            ins.uiAutomation.performGlobalAction(android.accessibilityservice.AccessibilityService.GLOBAL_ACTION_HOME)
            val until = System.currentTimeMillis() + 60_000
            while (item.phase == SentDownload.Phase.Running && System.currentTimeMillis() < until) Thread.sleep(200)
        }
        assertEquals(SentDownload.Phase.Done, item.phase)
        assertArrayEquals(all, item.file!!.readBytes())
        assertEquals(2, asked.size)
        assertEquals("bytes=1400000-", asked[1]["Range"])
        Thread.sleep(1_500)
        assertEquals(null, told())

        // Tapped again: asked whether it changed, not fetched.
        ins.runOnMainSync { SentDownloads.start(app, SentDownloads.key(null, route), "app-release.apk", route) { computer } }
        val until = System.currentTimeMillis() + 5_000
        while (item.phase == SentDownload.Phase.Running && System.currentTimeMillis() < until) Thread.sleep(50)
        assertEquals(SentDownload.Phase.Done, item.phase)
        assertEquals(3, asked.size)
        assertEquals("Mon, 28 Dec 2026 10:00:00 GMT", asked[2]["If-Modified-Since"])
    }
}
