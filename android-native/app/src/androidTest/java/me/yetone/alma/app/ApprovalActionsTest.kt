package me.yetone.alma.app

import android.Manifest
import android.app.Notification
import android.app.NotificationManager
import android.content.Context
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import java.util.concurrent.CopyOnWriteArrayList
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.networking.PendingApproval
import me.yetone.alma.relay.RelayResponseHead
import me.yetone.alma.relay.TunnelBody
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith

/** A tool that waits on you is allowed or denied from its notification, and the computer hears it (postmortem/540). */
@RunWith(AndroidJUnit4::class)
class ApprovalActionsTest {
    private class Computer : Backend {
        val answers = CopyOnWriteArrayList<String>()
        override val displayName = "test"
        override val isEncrypted = false
        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse {
            if (method != "POST" || path != "/api/handoff/tool-approvals") return HttpResponse(404, emptyMap(), ByteArray(0))
            answers += body!!.decodeToString()
            return HttpResponse(200, emptyMap(), """{"success":true}""".toByteArray())
        }
        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?): Pair<RelayResponseHead, TunnelBody> = error("no")
        override suspend fun socket(path: String): BackendSocket = error("no")
        override suspend fun shutdown() {}
    }

    private val ins = InstrumentationRegistry.getInstrumentation()
    private val context: Context = ins.targetContext
    private val shade = context.getSystemService(NotificationManager::class.java)
    private val computer = Computer()
    private val app get() = AlmaApplication.app

    private fun ask(id: String, command: String? = null, message: String? = null) =
        PendingApproval(id, "t-ask", null, "Allow ACP Tool Permission?", command, null, false, message)

    @Before fun open() {
        ins.uiAutomation.grantRuntimePermission(context.packageName, Manifest.permission.POST_NOTIFICATIONS)
        ins.runOnMainSync { app.useBackendForTesting(computer) }
    }

    @After fun close() {
        ins.runOnMainSync { app.seedApprovalsForTesting(emptyList()) }
        shade.cancelAll()
    }

    private fun until(what: String, ok: () -> Boolean) {
        val end = System.currentTimeMillis() + 8_000
        while (!ok()) { assertTrue(what, System.currentTimeMillis() < end); Thread.sleep(50) }
    }

    private fun Notification.press(word: String) {
        val i = listOf("Allow", "Deny").indexOf(word)
        assertEquals("the two buttons", 2, actions.size)
        actions[i].actionIntent.send()
    }

    private fun shown() = shade.activeNotifications.firstOrNull { it.tag == "question:t-ask" }?.notification

    @Test fun theLiveNotificationAnswersIt() {
        val a = ask("r-live", command = "npm\n  test")
        ins.runOnMainSync { app.seedApprovalsForTesting(listOf(a)) }
        val live = ReplyLive("t-ask", "Chat", ReplyLive.Waiting.Approval, null, ask = a)
        val n = ReplyKeepAlive.notification(context, live)
        assertTrue(n.extras.getCharSequence(Notification.EXTRA_TEXT).toString().endsWith("npm test"))
        n.press("Allow")
        until("the computer hears it") { computer.answers.isNotEmpty() }
        assertEquals("""{"requestId":"r-live","response":{"action":"allow_once"}}""", computer.answers.single())
        until("the card goes") { app.pendingApprovals.isEmpty() }
        assertEquals("a question has no Allow", 0, ReplyKeepAlive.notification(context, live.copy(waiting = ReplyLive.Waiting.Question, ask = null)).actions?.size ?: 0)
    }

    @Test fun theOneThatRingsAnswersItsOwnRequest() {
        val a = ask("r-one", message = "ACP requested permission for tool: Write")
        val b = ask("r-two", message = "ACP requested permission for tool: Edit")
        ins.runOnMainSync {
            app.seedApprovalsForTesting(listOf(a, b))
            PushCenter.noteApproval(app, a)
            PushCenter.noteApproval(app, b)
        }
        until("it rings") { shown()?.extras?.getCharSequence(Notification.EXTRA_TEXT)?.contains("Edit") == true }
        // The first is answered in the app: the later one's stays up.
        ins.runOnMainSync { PushCenter.removeApproval("r-one") }
        Thread.sleep(300)
        shown()!!.press("Deny")
        until("the computer hears it") { computer.answers.isNotEmpty() }
        assertEquals("""{"requestId":"r-two","response":{"action":"deny"}}""", computer.answers.single())
        until("it is taken down") { shown() == null }
        assertEquals(listOf("r-one"), app.pendingApprovals.map { it.requestId })
    }
}
