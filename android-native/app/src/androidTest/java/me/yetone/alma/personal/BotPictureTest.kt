package me.yetone.alma.personal

import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.graphics.Canvas
import android.graphics.Color
import android.graphics.Paint
import androidx.activity.ComponentActivity
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.asAndroidBitmap
import androidx.compose.ui.test.captureToImage
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.onRoot
import androidx.compose.ui.test.performClick
import androidx.compose.ui.unit.dp
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import kotlinx.coroutines.runBlocking
import me.yetone.alma.app.AlmaApplication
import me.yetone.alma.app.LocalApp
import me.yetone.alma.design.LocalDark
import me.yetone.alma.design.Theme
import me.yetone.alma.networking.AlmaApi
import me.yetone.alma.networking.ApiError
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.relay.RelayResponseHead
import me.yetone.alma.relay.TunnelBody
import me.yetone.alma.support.ImageCache
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import java.io.ByteArrayOutputStream
import java.io.File

/** A bot's own picture as its avatar (port of BotPictureTests.swift). */
@RunWith(AndroidJUnit4::class)
class BotPictureTest {
    @get:Rule val rule = createAndroidComposeRule<ComponentActivity>()

    private val id = "0123456789abcdef0123456789abcdef"

    /** A wide photo whose middle square is blue with a pale disc. */
    private val photo: ByteArray by lazy {
        val b = Bitmap.createBitmap(1800, 1200, Bitmap.Config.ARGB_8888)
        val c = Canvas(b)
        val p = Paint(Paint.ANTI_ALIAS_FLAG)
        c.drawColor(Color.RED)
        c.drawRect(300f, 0f, 1500f, 1200f, p.apply { color = Color.rgb(38, 110, 191) })
        c.drawCircle(900f, 600f, 400f, p.apply { color = Color.rgb(245, 214, 168) })
        ByteArrayOutputStream().also { b.compress(Bitmap.CompressFormat.JPEG, 95, it) }.toByteArray()
    }

    private inner class Computer(val picture: ByteArray, val old: Boolean = false) : Backend {
        @Volatile var sent: ByteArray? = null
        override val displayName = "test"
        override val isEncrypted = false
        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse = when {
            method == "POST" && path == "/api/bots/pictures" && !old -> {
                sent = java.util.Base64.getDecoder().decode(JsonValue.parse(body!!.decodeToString())!!["data"]!!.string!!)
                HttpResponse(200, emptyMap(), """{"id":"$id"}""".toByteArray())
            }
            path == BotPicture.path(id) -> HttpResponse(200, emptyMap(), picture)
            path == "/api/bots?all=1" -> HttpResponse(200, emptyMap(), """{"bots":[{"id":"alma","slug":"alma","name":"Alma",
                "isDefault":true,"enabled":true,"avatar":"f:pebble:calm:$id"}],"templates":[]}""".toByteArray())
            else -> HttpResponse(404, emptyMap(), ByteArray(0))
        }
        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?): Pair<RelayResponseHead, TunnelBody> = error("no")
        override suspend fun socket(path: String): BackendSocket = error("no")
        override suspend fun shutdown() {}
    }

    private fun shot(name: String) {
        val dir = InstrumentationRegistry.getInstrumentation().targetContext.getExternalFilesDir("bot-picture")!!
        val bmp = rule.onRoot().captureToImage().asAndroidBitmap()
        File(dir, "$name.png").outputStream().use { bmp.compress(Bitmap.CompressFormat.PNG, 100, it) }
    }

    @Test fun sentAsASmallSquare() {
        val square = BotPicture.square(photo)!!
        val b = BitmapFactory.decodeByteArray(square, 0, square.size)
        assertEquals(BotPicture.SIDE, b.width)
        assertEquals(BotPicture.SIDE, b.height)
        assertTrue("${square.size} bytes", square.size < 60_000)
        // The red sides are cut away.
        assertTrue("blue at the edge", Color.blue(b.getPixel(2, 160)) > 150 && Color.red(b.getPixel(2, 160)) < 90)
        assertNull(BotPicture.square("words".toByteArray()))

        val pc = Computer(square)
        assertEquals(id, runBlocking { AlmaApi(pc).saveBotPicture(square) })
        assertArrayEquals(square, pc.sent)
        // An older computer has no such route.
        try {
            runBlocking { AlmaApi(Computer(square, old = true)).saveBotPicture(square) }
            fail("saved on a computer that keeps no pictures")
        } catch (e: ApiError) {
            assertTrue(e.message!!, "Alma" in e.message!!)
        }
    }

    /** Alma's own picture stands where her face does (X: @LockUrLep, #387). */
    @Test fun almasOwn() {
        val app = AlmaApplication.app
        val pc = Computer(BotPicture.square(photo)!!)
        rule.runOnUiThread { app.useBackendForTesting(pc) }
        runBlocking { app.bots.refresh(AlmaApi(pc)) }
        assertEquals(id, app.bots.defaultPicture)
        rule.mainClock.autoAdvance = false
        rule.setContent {
            CompositionLocalProvider(LocalApp provides app) {
                Column(Modifier.background(Theme.Surface.background).padding(20.dp)) { MascotBadge(null, size = 100.dp) }
            }
        }
        var middle = 0
        for (i in 0 until 60) {
            Thread.sleep(100)
            rule.mainClock.advanceTimeBy(100)
            val b = rule.onRoot().captureToImage().asAndroidBitmap()
            val at = (70 * rule.density.density).toInt()
            middle = b.getPixel(at, at)
            if (Color.red(middle) > 235 && Color.blue(middle) < 190) break
        }
        shot("almas-own")
        assertTrue("her picture's middle is #${Integer.toHexString(middle)}",
            Color.red(middle) in 237..253 && Color.green(middle) in 206..222 && Color.blue(middle) in 156..180)
    }

    /** Shown once read, the face when the picture is gone, and the picker. */
    @Test fun shown() {
        val app = AlmaApplication.app
        val square = BotPicture.square(photo)!!
        rule.runOnUiThread { app.useBackendForTesting(Computer(square)) }
        val gone = "f".repeat(32)
        var dark by mutableStateOf(false)
        var avatar by mutableStateOf("f:cloud:happy:$id")
        rule.mainClock.autoAdvance = false
        rule.setContent {
            CompositionLocalProvider(LocalDark provides dark, LocalApp provides app) {
                Column(
                    Modifier.fillMaxWidth().background(Theme.Surface.background).padding(20.dp),
                    verticalArrangement = Arrangement.spacedBy(14.dp),
                ) {
                    for (size in listOf(18, 24, 40, 56)) Row(horizontalArrangement = Arrangement.spacedBy(14.dp)) {
                        for (mood in listOf(BotMood.IDLE, BotMood.THINKING, BotMood.NOTIFY, BotMood.ERROR, BotMood.SLEEP)) {
                            BotAvatarCircle(avatar = "f:cloud:happy:$id", colorHex = "#ec4899", size = size.dp, mood = mood)
                        }
                    }
                    BotAvatarCircle(avatar = "f:cloud:happy:$gone", colorHex = "#ec4899", size = 56.dp)
                    BotAvatarPicker(avatar, { avatar = it }, "#ec4899", {}, "mia")
                }
            }
        }
        val scope = app.api?.scope
        val end = System.currentTimeMillis() + 10_000
        while (ImageCache.cached(BotPicture.path(id), scope) == null) {
            assertTrue("the picture is read", System.currentTimeMillis() < end)
            rule.mainClock.advanceTimeBy(100)
            Thread.sleep(50)
        }
        for (scheme in listOf("light", "dark")) {
            dark = scheme == "dark"
            rule.mainClock.advanceTimeBy(1500)
            shot(scheme)
        }
        // Back to the face, and to the picture again without choosing anew.
        rule.onNodeWithText("Geometric").performClick()
        rule.mainClock.advanceTimeBy(500)
        assertEquals("f:cloud:happy", avatar)
        shot("face")
        rule.onNodeWithText("Photo").performClick()
        rule.mainClock.advanceTimeBy(500)
        assertEquals("f:cloud:happy:$id", avatar)
    }
}
