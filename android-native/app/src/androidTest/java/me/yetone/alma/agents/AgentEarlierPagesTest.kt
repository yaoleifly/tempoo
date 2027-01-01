package me.yetone.alma.agents

import android.accessibilityservice.AccessibilityServiceInfo
import android.app.UiAutomation
import android.graphics.Rect
import android.os.SystemClock
import android.view.InputDevice
import android.view.MotionEvent
import android.view.accessibility.AccessibilityNodeInfo
import androidx.activity.compose.setContent
import androidx.compose.runtime.CompositionLocalProvider
import androidx.test.core.app.ActivityScenario
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.delay
import me.yetone.alma.app.AppModel
import me.yetone.alma.app.LocalApp
import me.yetone.alma.app.AlmaActivity
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.relay.SocketMessage
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import java.time.Instant

/** Scrolled up with a finger, an agent's chat brings its earlier messages by
 *  itself, and what is being read doesn't move when they land. The touches go
 *  through the system (UiAutomation), so a page lands under a finger that is
 *  down and in the middle of a fling, as on a phone. */
@RunWith(AndroidJUnit4::class)
class AgentEarlierPagesTest {
    /** Three items to a turn (a message, a call, a reply), sixty to a page. */
    private val turns = 60

    private inner class Mac(val pageMs: Long, var failures: Int = 0) : Backend {
        override val displayName = "Mac mini"
        override val isEncrypted = true
        @Volatile var asked = 0
        private fun json(v: JsonValue) = HttpResponse(200, mapOf("content-type" to "application/json"), v.encoded())
        private fun iso(secondsAgo: Long) = Instant.now().minusSeconds(secondsAgo).toString()

        private fun item(i: Int): JsonValue {
            val turn = i / 3
            val t = iso(100_000L - i * 40)
            return when (i % 3) {
                0 -> JsonValue.of("id" to "x$i", "kind" to "user", "time" to t, "text" to "Question $turn: why does the archive fail on CI?")
                1 -> JsonValue.of("id" to "x$i", "kind" to "tool", "time" to t, "tool" to JsonValue.of("id" to "k$i", "name" to "Bash", "done" to true, "summary" to "rg archive"))
                else -> JsonValue.of(
                    "id" to "x$i", "kind" to "assistant", "time" to t,
                    "text" to "Answer $turn. " + "The vendored framework only has an older slice, so the linker skips it once the target moves on. ".repeat(2 + turn * 7 % 6),
                )
            }
        }

        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse = when {
            path.startsWith("/api/herdr/info") -> json(JsonValue.of("online" to true))
            path.startsWith("/api/herdr/mutes") -> json(JsonValue.of("workspaces" to JsonValue.Arr(emptyList()), "tabs" to JsonValue.Arr(emptyList())))
            path.startsWith("/api/herdr/chat?") -> {
                val before = Regex("[?&]before=(\\d+)").find(path)?.groupValues?.get(1)?.toInt()
                if (before != null) {
                    asked += 1
                    delay(pageMs)
                }
                if (before != null && failures > 0) {
                    failures -= 1
                    HttpResponse(502, emptyMap(), "{}".toByteArray())
                } else if (path.contains("since=")) {
                    json(JsonValue.of("session_id" to "s-p3", "page" to JsonValue.of("start" to turns * 3, "end" to 1_000_000, "items" to JsonValue.Arr(emptyList()))))
                } else {
                    val end = before ?: (turns * 3)
                    val start = maxOf(0, end - 60)
                    json(JsonValue.of(
                        "session_id" to "s-p3",
                        "page" to JsonValue.of("start" to start, "end" to (before ?: 1_000_000), "items" to JsonValue.Arr((start until end).map { item(it) })),
                    ))
                }
            }
            path.startsWith("/api/herdr/rpc") -> json(JsonValue.of("result" to JsonValue.of("ok" to true)))
            else -> HttpResponse(404, mapOf("content-type" to "application/json"), """{"error":"Route not found"}""".toByteArray())
        }

        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?) = throw IllegalStateException("offline")

        override suspend fun socket(path: String): BackendSocket {
            if (!path.startsWith("/ws/herdr?")) throw IllegalStateException("offline")
            val snapshot = JsonValue.of(
                "version" to "0.9.0",
                "workspaces" to JsonValue.Arr(listOf(JsonValue.of("workspace_id" to "w1", "label" to "alma", "tab_count" to 1))),
                "tabs" to JsonValue.Arr(listOf(JsonValue.of("tab_id" to "t3", "workspace_id" to "w1", "number" to 1, "label" to "Archive", "agent_status" to "done"))),
                "panes" to JsonValue.Arr(listOf(JsonValue.of(
                    "pane_id" to "p3", "tab_id" to "t3", "workspace_id" to "w1", "agent" to "claude", "agent_status" to "done",
                    "cwd" to "/Users/me/alma", "turn_title" to "Why does the archive fail",
                    "agent_session" to JsonValue.of("agent" to "claude", "kind" to "id", "value" to "s-p3"),
                ))),
            )
            val ch = Channel<SocketMessage>(Channel.UNLIMITED)
            ch.trySend(SocketMessage.Text(JsonValue.of("type" to "snapshot", "seq" to 1, "snapshot" to snapshot).encoded().toString(Charsets.UTF_8)))
            return object : BackendSocket {
                override val messages = ch
                override suspend fun send(text: String) {}
                override suspend fun close() { ch.close() }
            }
        }

        override suspend fun shutdown() {}
    }

    private val instrumentation get() = InstrumentationRegistry.getInstrumentation()
    private val automation by lazy {
        instrumentation.getUiAutomation(UiAutomation.FLAG_DONT_SUPPRESS_ACCESSIBILITY_SERVICES).also { a ->
            a.serviceInfo = a.serviceInfo.apply { flags = flags or AccessibilityServiceInfo.FLAG_RETRIEVE_INTERACTIVE_WINDOWS }
        }
    }
    private val metrics get() = instrumentation.targetContext.resources.displayMetrics

    private fun nodes(visit: (String, Rect) -> Unit) {
        fun walk(n: AccessibilityNodeInfo?, depth: Int) {
            if (n == null || depth > 40) return
            n.text?.toString()?.let { t ->
                val r = Rect()
                n.getBoundsInScreen(r)
                if (r.height() > 1) visit(t, r)
            }
            for (c in 0 until n.childCount) walk(n.getChild(c), depth + 1)
        }
        if (android.os.Build.VERSION.SDK_INT >= 34) automation.clearCache()
        automation.windows.forEach { walk(it.root, 0) }
    }

    /** The turns on the screen and where the bottom of each one's question
     *  is (its top is cut off by the edge it leaves over). */
    private fun onScreen(): Map<Int, Int> {
        val out = HashMap<Int, Int>()
        nodes { t, r -> Regex("^Question (\\d+):").find(t)?.let { out[it.groupValues[1].toInt()] = r.bottom } }
        return out
    }

    private fun shows(t: String): Boolean {
        var found = false
        nodes { s, _ -> if (s.contains(t)) found = true }
        return found
    }

    private fun waitUntil(ms: Long, what: String, cond: () -> Boolean) {
        val end = SystemClock.uptimeMillis() + ms
        while (!cond()) {
            if (SystemClock.uptimeMillis() > end) throw AssertionError("timed out: $what")
            Thread.sleep(50)
        }
    }

    private fun inject(action: Int, down: Long, x: Float, y: Float) {
        val ev = MotionEvent.obtain(down, SystemClock.uptimeMillis(), action, x, y, 0)
        ev.source = InputDevice.SOURCE_TOUCHSCREEN
        automation.injectInputEvent(ev, true)
        ev.recycle()
    }

    /** A finger carried from [fromY] to [toY] over [moveMs], rested [restMs]
     *  there, and lifted: a fling when it doesn't rest. */
    private fun swipe(fromY: Float, toY: Float, moveMs: Long, restMs: Long) {
        val x = metrics.widthPixels * 0.5f
        val down = SystemClock.uptimeMillis()
        inject(MotionEvent.ACTION_DOWN, down, x, fromY)
        val steps = (moveMs / 12).coerceAtLeast(1)
        for (s in 1..steps) {
            Thread.sleep(12)
            inject(MotionEvent.ACTION_MOVE, down, x, fromY + (toY - fromY) * s / steps)
        }
        val rest = SystemClock.uptimeMillis() + restMs
        while (SystemClock.uptimeMillis() < rest) {
            Thread.sleep(16)
            inject(MotionEvent.ACTION_MOVE, down, x, toY)
        }
        inject(MotionEvent.ACTION_UP, down, x, toY)
    }

    private fun chat(mac: Mac, go: () -> Unit) {
        val app = AppModel()
        app.useBackendForTesting(mac, asBackend = true)
        val agents = AgentsModel(mac, CoroutineScope(SupervisorJob() + Dispatchers.Main))
        app.useAgentsForTesting(agents)
        agents.start()
        ActivityScenario.launch(AlmaActivity::class.java).use { scenario ->
            scenario.onActivity { a -> a.setContent { CompositionLocalProvider(LocalApp provides app) { AgentPaneView("p3") } } }
            waitUntil(30_000, "the conversation") { shows("Answer ${turns - 1}.") }
            Thread.sleep(1500)
            assertEquals("a chat at its end asked for what came long before", 0, mac.asked)
            go()
        }
        agents.stop()
    }

    /** Slow drags, the finger resting at the end of each: every one takes the
     *  page as far as the finger went, a page landing or not. */
    @Test fun dragsUpReachTheFirstMessage() {
        val mac = Mac(pageMs = 250)
        chat(mac) {
            val h = metrics.heightPixels
            var last = onScreen()
            var lowest = last.keys.minOrNull() ?: Int.MAX_VALUE
            var far = 0
            var k = 0
            while (lowest > 0 && k < 200) {
                k += 1
                swipe(h * 0.3f, h * 0.65f, 220, 200)
                val now = onScreen()
                for ((turn, y) in now) {
                    val went = y - (last[turn] ?: continue)
                    println("EARLIER drag $k turn $turn went $went")
                    if (far == 0) far = went
                    // At the first message there is no more to go.
                    val short = if (0 in now) went in 0..far + 60 else kotlin.math.abs(went - far) < 60
                    assertTrue("turn $turn went $went under a finger that took it $far", short)
                }
                now.keys.minOrNull()?.let {
                    assertTrue("from turn $lowest to $it", lowest == Int.MAX_VALUE || it >= lowest - 3)
                    lowest = minOf(lowest, it)
                }
                last = now
            }
            assertEquals("the first message never came", 0, lowest)
            assertTrue(!shows("Load earlier messages"))
            assertEquals(2, mac.asked)
        }
    }

    /** Flung up again and again over pages that take a moment: nothing
     *  tapped, nothing jumped over. */
    @Test fun flingsUpReachTheFirstMessage() {
        val mac = Mac(pageMs = 700)
        chat(mac) {
            val h = metrics.heightPixels
            var lowest = onScreen().keys.minOrNull() ?: turns
            var k = 0
            while (lowest > 0 && k < 80) {
                k += 1
                swipe(h * 0.3f, h * 0.6f, 90, 0)
                Thread.sleep(500)
                val low = onScreen().keys.minOrNull() ?: continue
                println("EARLIER fling $k from $lowest to $low")
                assertTrue("a fling went from turn $lowest to $low", low > lowest - 14)
                lowest = minOf(lowest, low)
            }
            assertEquals("the first message never came", 0, lowest)
            assertEquals(2, mac.asked)
        }
    }

    /** At rest at the very top as the page lands, the first one failing:
     *  nothing on the screen moves, and it comes with nothing touched. */
    @Test fun aPageLandingLeavesTheScreenAlone() {
        val mac = Mac(pageMs = 2500, failures = 1)
        chat(mac) {
            val h = metrics.heightPixels
            val first = turns - 20
            var k = 0
            while (!shows("Load earlier messages") && onScreen()[first] == null && k < 30) {
                k += 1
                swipe(h * 0.3f, h * 0.7f, 90, 0)
            }
            swipe(h * 0.3f, h * 0.7f, 90, 0)
            // Still, and the row at the top through each of its states: on its
            // way, not come, on its way again.
            waitUntil(10_000, "the list to come to rest") { val a = onScreen(); Thread.sleep(200); a == onScreen() }
            val before = onScreen()
            println("EARLIER rest before $before asked ${mac.asked}")
            assertTrue("the first message of the page isn't on the screen", before[first] != null)
            fun still(at: Map<Int, Int>) {
                for ((turn, y) in before) assertEquals("turn $turn moved", y.toFloat(), (at[turn] ?: -1).toFloat(), 1f)
            }
            waitUntil(15_000, "a second try") { still(onScreen()); mac.asked == 2 }
            Thread.sleep(3500)
            val after = onScreen()
            println("EARLIER rest after $after")
            still(after)
            swipe(h * 0.3f, h * 0.7f, 220, 200)
            assertTrue("nothing came above", (onScreen().keys.minOrNull() ?: turns) < first)
        }
    }
}
