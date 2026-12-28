package me.yetone.alma.app

import android.Manifest
import android.app.Notification
import android.app.NotificationManager
import android.app.RemoteInput
import android.content.Context
import android.content.Intent
import android.graphics.Bitmap
import android.os.Bundle
import android.os.ParcelFileDescriptor
import androidx.core.app.NotificationCompat
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.core.app.ActivityScenario
import androidx.test.platform.app.InstrumentationRegistry
import java.io.File
import java.net.URI
import java.util.concurrent.CopyOnWriteArrayList
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.runBlocking
import me.yetone.alma.R
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.networking.ThreadSocket
import me.yetone.alma.pairing.PairingLink
import me.yetone.alma.relay.RelayResponseHead
import me.yetone.alma.relay.SocketMessage
import me.yetone.alma.relay.TunnelBody
import me.yetone.alma.support.JsonValue
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith

/** The notification of a running reply is answered in place: the words join
 *  the turn under way (postmortem/563). */
@RunWith(AndroidJUnit4::class)
class ReplyFromNotificationTest {
    /** A computer whose every chat has a turn under way. */
    private class Computer : Backend {
        val frames = CopyOnWriteArrayList<JsonValue>()
        override val displayName = "test"
        override val isEncrypted = false
        private fun json(v: JsonValue) = HttpResponse(200, mapOf("content-type" to "application/json"), v.encoded())
        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse {
            val id = Regex("^/api/threads/([^/?]+)(\\?|$)").find(path)?.groupValues?.get(1)
                ?: return HttpResponse(404, emptyMap(), ByteArray(0))
            return json(JsonValue.of(
                "id" to id, "title" to "Release notes", "createdAt" to "2026-12-26T00:00:00.000Z", "updatedAt" to "2026-12-26T00:00:00.000Z",
                "isGenerating" to true, "messages" to JsonValue.Arr(emptyList()),
            ))
        }
        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?): Pair<RelayResponseHead, TunnelBody> = error("no")
        override suspend fun socket(path: String): BackendSocket = object : BackendSocket {
            override val messages = Channel<SocketMessage>(Channel.UNLIMITED)
            override suspend fun send(text: String) { JsonValue.parse(text.toByteArray())?.let { frames += it } }
            override suspend fun close() { messages.close() }
        }
        override suspend fun shutdown() {}

        val said get() = frames.filter { it["type"]?.string in setOf("steer_generation", "generate_response") }
    }

    private val ins = InstrumentationRegistry.getInstrumentation()
    private val context: Context = ins.targetContext
    private val computer = Computer()
    private val live = ThreadSocket(computer)
    private val app get() = AlmaApplication.app

    @Before fun open() {
        ins.uiAutomation.grantRuntimePermission(context.packageName, Manifest.permission.POST_NOTIFICATIONS)
        runBlocking { live.start() }
        ins.runOnMainSync { app.useBackendForTesting(computer, live = live) }
        until("the link is up") { live.isConnected }
    }

    @After fun close() {
        runBlocking { live.stop() }
        context.getSystemService(NotificationManager::class.java).cancelAll()
    }

    private fun until(what: String, ok: () -> Boolean) {
        val end = System.currentTimeMillis() + 8_000
        while (!ok()) { assertTrue(what, System.currentTimeMillis() < end); Thread.sleep(50) }
    }

    private fun card(id: String, change: (ReplyLive) -> ReplyLive = { it }) =
        ReplyKeepAlive.notification(context, change(ReplyLive(id, "Release notes", null, null, canReply = true)))

    private fun Notification.answer(words: String) {
        val reply = actions[1]
        val field = reply.remoteInputs.single()
        val intent = Intent()
        RemoteInput.addResultsToIntent(reply.remoteInputs, intent, Bundle().apply { putCharSequence(field.resultKey, words) })
        reply.actionIntent.send(context, 0, intent)
    }

    @Test fun theWordsJoinTheTurnOfTheOpenChat() {
        ins.runOnMainSync { app.threadModel("t-open") }
        until("the chat is read") { app.openThreadModel("t-open")?.isGenerating == true }
        card("t-open").answer(" Also in French, please ")
        until("the computer has them") { computer.said.isNotEmpty() }
        val frame = computer.said.single()
        assertEquals("steer_generation", frame["type"]?.string)
        assertEquals("t-open", frame["data"]?.get("threadId")?.string)
        assertTrue(frame.encoded().decodeToString().contains("\"Also in French, please\""))
    }

    @Test fun aChatLeftLongAgoIsReadAgainAndGetsThem() {
        assertNull(app.openThreadModel("t-left"))
        card("t-left").answer("Shorter, please")
        until("the computer has them") { computer.said.isNotEmpty() }
        assertEquals("steer_generation", computer.said.single()["type"]?.string)
        assertEquals("t-left", computer.said.single()["data"]?.get("threadId")?.string)
        Thread.sleep(500)
        assertEquals("once", 1, computer.said.size)
    }

    @Test fun theButtonsAreThereWhenTheyCanBeUsed() {
        fun Notification.words() = actions.orEmpty().map { it.title.toString() }
        assertEquals(listOf("Stop", "Reply"), card("t").words())
        assertEquals("a message being rewritten would be replaced", listOf("Stop"), card("t") { it.copy(canReply = false) }.words())
        assertEquals("a question is answered in the app", emptyList<String>(), card("t") { it.copy(waiting = ReplyLive.Waiting.Question) }.words())
        assertEquals("Couldn't send", card("t") { it.copy(unsent = true) }.extras.getCharSequence(Notification.EXTRA_TEXT).toString())
    }

    /** Xiaomi's card leaves out a button with a field: there "Reply" opens
     *  the chat, its keyboard up. */
    @Test fun whereTheCardHasNoFieldsReplyOpensTheChatToWriteIn() {
        val card = ReplyKeepAlive.notification(context, ReplyLive("t-write", "Release notes", null, null, canReply = true), fields = false)
        assertEquals(listOf("Stop", "Reply"), card.actions.map { it.title.toString() })
        assertNull(card.actions[1].remoteInputs)
        // Paired, or the app shows its pairing page and no chat.
        ins.runOnMainSync {
            app.pair(PairingLink(URI("http://127.0.0.1:9"), e2e = false, code = "test"))
            app.useBackendForTesting(computer, live = live)
        }
        ActivityScenario.launch<AlmaActivity>(Intent(context, AlmaActivity::class.java)).use {
            card.actions[1].actionIntent.send()
            until("the chat is there, its field with the cursor") { app.openThreadModel("t-write")?.composerFocused == true }
            until("the keyboard is up") { shell("dumpsys input_method").contains("mInputShown=true") }
            Thread.sleep(1_000)
            shot("reply-opens-chat")
        }
        ins.runOnMainSync { app.unpair() }
    }

    /** For looking at: the card as Xiaomi's phones get it, in the open shade. */
    @Test fun theCardInTheShade() {
        val shade = context.getSystemService(NotificationManager::class.java)
        for (night in listOf(true, false)) {
            shell("cmd uimode night " + if (night) "yes" else "no")
            until("the look has changed") { (LiveUpdate.ink(context) == -1) == night }
            val card = ReplyKeepAlive.notification(context, ReplyLive("t", "Release notes", null, null, canReply = true), fields = false)
            assertEquals(if (night) 0xFFFFFFFF.toInt() else 0xFF1C1C1E.toInt(), card.color)
            assertNull("one picture of Alma, at the left", card.getLargeIcon())
            shade.notify(77, NotificationCompat.Builder(context, card).setSmallIcon(R.drawable.ic_stat_alma_line).build())
            until("it is shown") { shade.activeNotifications.any { it.id == 77 } }
            shell("cmd statusbar expand-notifications")
            Thread.sleep(2_000)
            shot(if (night) "card-dark" else "card-light")
            shell("cmd statusbar collapse")
            Thread.sleep(500)
        }
    }

    private fun shell(command: String): String =
        ParcelFileDescriptor.AutoCloseInputStream(ins.uiAutomation.executeShellCommand(command)).use { it.readBytes().decodeToString() }

    private fun shot(name: String) {
        val dir = File(context.getExternalFilesDir(null), "island-shots").apply { mkdirs() }
        File(dir, "$name.png").outputStream().use { ins.uiAutomation.takeScreenshot().compress(Bitmap.CompressFormat.PNG, 100, it) }
    }
}
