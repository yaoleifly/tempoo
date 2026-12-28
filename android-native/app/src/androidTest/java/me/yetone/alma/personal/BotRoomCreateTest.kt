package me.yetone.alma.personal

import android.graphics.Bitmap
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.test.hasSetTextAction
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onFirst
import androidx.compose.ui.test.onLast
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import androidx.compose.ui.test.performTextInput
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import kotlinx.coroutines.runBlocking
import me.yetone.alma.app.AlmaApplication
import me.yetone.alma.app.LocalApp
import me.yetone.alma.design.LocalDark
import me.yetone.alma.design.ProvideGlass
import me.yetone.alma.design.Theme
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.relay.RelayResponseHead
import me.yetone.alma.relay.TunnelBody
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.L10n
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import java.io.File
import java.util.concurrent.CopyOnWriteArrayList

/** A new bot is made from a room's member list and joins the room
 *  (X: @Tom75921632 had to make it on the Bots page first), and each member
 *  says which model it answers with. */
@RunWith(AndroidJUnit4::class)
class BotRoomCreateTest {
    @get:Rule val rule = createAndroidComposeRule<androidx.activity.ComponentActivity>()
    private val app = AlmaApplication.app
    private val before = L10n.choice

    @After fun back() = rule.runOnUiThread { L10n.set(before) }

    private class Computer : Backend {
        val asked = CopyOnWriteArrayList<String>()
        private val bots = CopyOnWriteArrayList(
            listOf(
                """{"id":"ann","slug":"ann","name":"Ann","color":"#3b82f6","enabled":true,"model":"p2:gpt-5.6"}""",
                """{"id":"ben","slug":"ben","name":"Ben","color":"#10b981","enabled":true}""",
                """{"id":"cleo","slug":"cleo","name":"Cleo","color":"#ec4899","enabled":true,"model":"a-very-long-local-model-name-instruct-q4_K_M"}""",
                """{"id":"dan","slug":"dan","name":"Dan","color":"#f59e0b","enabled":true}""",
            ),
        )
        private val members = CopyOnWriteArrayList(
            listOf(
                """{"botId":"ann","slug":"ann","name":"Ann","color":"#3b82f6","role":"lead"}""",
                """{"botId":"ben","slug":"ben","name":"Ben","color":"#10b981","role":"member"}""",
                """{"botId":"cleo","slug":"cleo","name":"Cleo","color":"#ec4899","role":"member"}""",
            ),
        )
        override val displayName = "test"
        override val isEncrypted = false
        private fun room() = """{"threadId":"r","title":"Design room","mode":"group","members":[${members.joinToString(",")}]}"""

        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse {
            val sent = body?.let { JsonValue.parse(String(it)) }
            if (method == "POST") asked += "$path ${sent?.get("name")?.string ?: sent?.get("botId")?.string}"
            val a = when ("$method ${path.substringBefore('?')}") {
                "GET /api/bots" -> """{"bots":[${bots.joinToString(",")}],"templates":[]}"""
                "GET /api/rooms" -> """{"rooms":[${room()}]}"""
                "GET /api/groups/targets" -> """{"targets":[],"memberships":[],"bindings":[]}"""
                "GET /api/settings" -> """{"chat":{"defaultModel":"p1:claude-opus-5-6"}}"""
                "GET /api/models" -> """{"data":[{"providerId":"p1","id":"claude-opus-5-6","name":"Claude Opus 5.6"},{"providerId":"p2","id":"gpt-5.6","name":"GPT-5.6"}]}"""
                "POST /api/bots" -> """{"id":"new","slug":"${sent!!["name"]!!.string!!.lowercase()}","name":"${sent["name"]!!.string}","enabled":true}""".also { bots += it }
                "POST /api/rooms/r/members" -> {
                    val bot = JsonValue.parse(bots.first { sent!!["botId"]!!.string == JsonValue.parse(it)!!["id"]!!.string })!!
                    members += """{"botId":"${bot["id"]!!.string}","slug":"${bot["slug"]!!.string}","name":"${bot["name"]!!.string}","role":"member"}"""
                    room()
                }
                else -> return HttpResponse(404, emptyMap(), ByteArray(0))
            }
            return HttpResponse(200, mapOf("content-type" to "application/json"), a.toByteArray())
        }
        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?): Pair<RelayResponseHead, TunnelBody> = error("no")
        override suspend fun socket(path: String): BackendSocket = error("no")
        override suspend fun shutdown() {}
    }

    private fun save(name: String) {
        rule.waitForIdle()
        Thread.sleep(600)
        val dir = InstrumentationRegistry.getInstrumentation().targetContext.getExternalFilesDir("lt-shots")!!
        val bmp = InstrumentationRegistry.getInstrumentation().uiAutomation.takeScreenshot()
        File(dir, "$name.png").outputStream().use { bmp.compress(Bitmap.CompressFormat.PNG, 100, it) }
    }

    private fun shows(text: String) = rule.waitUntil(8_000) { rule.onAllNodesWithText(text).fetchSemanticsNodes().isNotEmpty() }

    private fun run(lang: String, dark: Boolean, tag: String) {
        val c = Computer()
        rule.runOnUiThread { L10n.set(lang); app.useBackendForTesting(c) }
        runBlocking { app.refreshSettings(); app.refreshModels(); app.bots.refresh(app.api) }
        var room by mutableStateOf(app.bots.rooms.first())
        rule.setContent {
            CompositionLocalProvider(LocalDark provides dark, LocalApp provides app) {
                room = app.bots.rooms.first()
                ProvideGlass { Box(Modifier.fillMaxSize().background(Theme.Surface.background).statusBarsPadding()) { BotRoomBannerView(app, room) } }
            }
        }
        rule.waitForIdle()
        rule.onNodeWithContentDescription(L10n.tr("Manage room members")).performClick()
        shows("@ann · GPT-5.6")
        rule.onNodeWithText("@ben · Claude Opus 5.6").assertExists()
        save("room-members-$tag")
        rule.onNodeWithText(L10n.tr("Create Bot")).performScrollTo().performClick()
        rule.waitUntil(8_000) { rule.onAllNodes(hasSetTextAction()).fetchSemanticsNodes().isNotEmpty() }
        save("room-create-$tag")
        rule.onAllNodes(hasSetTextAction()).onFirst().performTextInput("Zoe")
        rule.onAllNodesWithText(L10n.tr("Create Bot")).onLast().performScrollTo().performClick()
        shows("@zoe · Claude Opus 5.6")
        assertEquals(listOf("/api/bots Zoe", "/api/rooms/r/members new"), c.asked.filter { it.startsWith("/api/bots") || it.contains("/members") })
        rule.waitUntil(8_000) { rule.onAllNodes(hasSetTextAction()).fetchSemanticsNodes().isEmpty() }
        save("room-joined-$tag")
    }

    @Test fun aNewBotJoinsTheRoom() = run(L10n.EN, dark = false, tag = "en")
    @Test fun aNewBotJoinsTheRoomInTheDark() = run(L10n.ZH, dark = true, tag = "zh-dark")
}
