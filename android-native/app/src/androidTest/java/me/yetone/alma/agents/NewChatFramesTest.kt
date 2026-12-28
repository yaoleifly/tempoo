package me.yetone.alma.agents

import android.graphics.Bitmap
import android.os.Handler
import android.os.Looper
import android.view.Choreographer
import androidx.activity.compose.setContent
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.test.hasContentDescription
import androidx.compose.ui.test.hasSetTextAction
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.junit4.createEmptyComposeRule
import androidx.compose.ui.test.onLast
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performTextInput
import androidx.core.view.ViewCompat
import androidx.core.view.WindowInsetsCompat
import androidx.test.core.app.ActivityScenario
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import java.io.File
import java.util.concurrent.CountDownLatch
import kotlin.math.abs
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.channels.Channel
import me.yetone.alma.app.AlmaActivity
import me.yetone.alma.app.AppModel
import me.yetone.alma.app.LocalApp
import me.yetone.alma.design.LocalReduceMotion
import me.yetone.alma.design.NavPath
import me.yetone.alma.design.NavStack
import me.yetone.alma.design.Theme
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith

/** A new chat's first message, a frame at a time: from the field to its
 *  bubble on the page that starts the chat, and on into the chat, which takes
 *  that page's place with the bubble, the composer and the keyboard where they
 *  were (postmortem/629). With `-e shots 1` the frames are kept in send-frames/. */
@RunWith(AndroidJUnit4::class)
class NewChatFramesTest {
    @get:Rule val rule = createEmptyComposeRule()

    @After fun over() = PendingTabs.clear()

    private inner class Page(val scenario: ActivityScenario<AlmaActivity>, val mac: SayingMac, val chat: AgentChatModel, val t: PendingTab, val path: NavPath, val name: String) {
        /** What the computer says of the start, then the chat it made (null). */
        lateinit var steps: Channel<WorktreeStep?>
        private val density = InstrumentationRegistry.getInstrumentation().targetContext.resources.displayMetrics.density
        private val main = Handler(Looper.getMainLooper())
        private val trace = StringBuilder("frame,event,what,by,left,top,right,bottom\n")
        private val shots = InstrumentationRegistry.getArguments().getString("shots") == "1"
        private val dir = InstrumentationRegistry.getInstrumentation().targetContext.getExternalFilesDir("send-frames")!!
        private var n = 0
        private var event = ""
        private var words = ""
        private var last: Pair<String, Rect>? = null
        private var field: Rect? = null
        private var ime = -1
        private val wrong = ArrayList<String>()

        private fun <R> onMain(body: () -> R): R {
            var r: Result<R>? = null
            InstrumentationRegistry.getInstrumentation().runOnMainSync { r = runCatching(body) }
            return r!!.getOrThrow()
        }

        private fun keyboard(): Int {
            var h = 0
            scenario.onActivity { h = ViewCompat.getRootWindowInsets(it.window.decorView)?.getInsets(WindowInsetsCompat.Type.ime())?.bottom ?: 0 }
            return h
        }

        private fun near(a: Rect, b: Rect) = abs(a.top - b.top) <= density && abs(a.bottom - b.bottom) <= density && abs(a.right - b.right) <= density

        fun frames(count: Int, what: String) { event = what; repeat(count) { frame() } }

        private fun frame() {
            rule.mainClock.advanceTimeByFrame()
            val drawn = CountDownLatch(1)
            main.post { Choreographer.getInstance().postFrameCallback { main.post { drawn.countDown() } } }
            drawn.await()
            n += 1
            // The words: in flight on either page, else as their bubble, which
            // both pages have, one over the other, while the one gives way.
            val flying = onMain {
                val key = t.first?.key
                (if (key != null && t.flight.hides(key)) t.flight.drawn?.box else null) ?: chat.flight.launch?.let { chat.flight.drawn?.box }
            }
            val rows = rule.onAllNodes(hasText(words) and !hasSetTextAction()).fetchSemanticsNodes().map { it.boundsInWindow }.filter { it.height > 1f }
            val seen = flying?.let { listOf("flight" to it) } ?: rows.map { "bubble" to it }
            seen.forEach { (by, r) -> trace.append("$n,$event,words,$by,${r.left},${r.top},${r.right},${r.bottom}\n") }
            if (onMain { t.swapped && t.flight.launch != null }) wrong += "$event, frame $n: the chat has the words in their place while they still fly"
            if (seen.isEmpty()) wrong += "$event, frame $n: the words are nowhere"
            if (seen.size > 1 && seen.any { !near(it.second, seen[0].second) }) wrong += "$event, frame $n: the words stand in two places ${seen.map { it.second }}"
            val now = seen.firstOrNull()
            val was = last
            if (was != null && now != null) {
                val flies = was.first == "flight" && now.first == "flight"
                val dy = abs(now.second.bottom - was.second.bottom) / density
                val dx = (if (flies) abs(now.second.left - was.second.left) else abs(now.second.right - was.second.right)) / density
                val far = if (flies) FLIGHT else LEAP
                if (dy > far || dx > far) wrong += "$event, frame $n: the words leap ${dx.toInt()}, ${dy.toInt()} dp (${was.first} to ${now.first})"
            }
            if (now != null) last = now
            // The composer, of whichever page.
            val fields = rule.onAllNodes(hasSetTextAction()).fetchSemanticsNodes().map { it.boundsInWindow }
            fields.forEach { r -> trace.append("$n,$event,field,,${r.left},${r.top},${r.right},${r.bottom}\n") }
            val box = fields.lastOrNull()
            val before = field
            if (box == null) wrong += "$event, frame $n: no composer"
            else if (before != null && (abs(box.bottom - before.bottom) > LEAP * density || fields.any { !near(it, box) })) {
                wrong += "$event, frame $n: the composer leaps from $before to $fields"
            }
            if (box != null) field = box
            val up = keyboard()
            trace.append("$n,$event,keyboard,,0,$up,0,0\n")
            if (ime > 0 && up < ime - 2 * density) wrong += "$event, frame $n: the keyboard goes down from $ime to $up"
            ime = up
            if (shots) {
                val b = InstrumentationRegistry.getInstrumentation().uiAutomation.takeScreenshot()
                val small = Bitmap.createScaledBitmap(b, b.width / 3, b.height / 3, true)
                File(dir, "$name-%04d-%s.jpg".format(n, event.replace(' ', '_'))).outputStream().use { small.compress(Bitmap.CompressFormat.JPEG, 85, it) }
            }
        }

        fun send(text: String) {
            rule.mainClock.autoAdvance = true
            rule.onNode(hasSetTextAction()).performTextInput(text)
            rule.waitForIdle()
            // The keyboard comes up in its own time.
            Thread.sleep(700)
            rule.waitForIdle()
            rule.mainClock.autoAdvance = false
            words = text
            last = null
            field = null
            rule.onAllNodes(hasContentDescription("Send")).onLast().performClick()
        }

        /** The computer has the chat, and the message in it. */
        fun made() { steps.trySend(null) }

        fun tap(label: String) { rule.onAllNodes(hasText(label)).onLast().performClick() }

        fun done() {
            File(dir, "$name.csv").writeText(trace.toString())
            assertEquals("${wrong.size} wrong:\n" + wrong.take(30).joinToString("\n"), 0, wrong.size)
        }
    }

    private fun page(name: String, worktree: Boolean = true, still: Boolean = false, body: Page.() -> Unit) {
        val mac = SayingMac(emptyList())
        val app = AppModel()
        app.useBackendForTesting(mac, asBackend = true)
        val agents = AgentsModel(mac, CoroutineScope(SupervisorJob() + Dispatchers.Main))
        emptyBox(agents)
        ActivityScenario.launch(AlmaActivity::class.java).use { scenario ->
            val path = NavPath()
            var steps = Channel<WorktreeStep?>(Channel.UNLIMITED)
            lateinit var page: Page
            scenario.onActivity { a ->
                agents.devShow(DevHerdrFixture.here())
                app.useAgentsForTesting(agents)
                val launch = AgentLaunchChoice(AgentKind.Claude) { null }
                launch.devSet(DevHerdrFixture.launchCatalog(AgentKind.Claude))
                val chat = agents.chatModel("p3")
                val t = PendingTabs.begin("alma", "main", path, agentName = "Claude", lazy = true, worktree = worktree, agent = AgentKind.Claude, launch = launch) { _, prompt, onStep ->
                    for (s in steps) {
                        if (s == null) break
                        if (s.step == "fail") throw AgentError(s.detail)
                        onStep(s)
                    }
                    chat.sent(chat.send(prompt!!), app.scope)
                    CreatedTab("p3")
                }
                page = Page(scenario, mac, chat, t, path, name).also { it.steps = steps }
                path.ids = listOf(t.route)
                a.setContent {
                    CompositionLocalProvider(LocalApp provides app, LocalReduceMotion provides still) {
                        NavStack(path, root = { Box(Modifier.fillMaxSize().background(Theme.Surface.background)) }) { AgentRoute.Page(app, it) }
                    }
                }
            }
            rule.waitUntil(20_000) { rule.onAllNodes(hasSetTextAction()).fetchSemanticsNodes().isNotEmpty() }
            Thread.sleep(1200)
            rule.waitForIdle()
            page.body()
            page.done()
        }
    }

    private fun Page.start(text: String) {
        send(text)
        frames(30, "sent")
        steps.trySend(WorktreeStep("repo", "alma"))
        steps.trySend(WorktreeStep("fetch", "origin"))
        frames(14, "starting")
        made()
        frames(40, "made")
        assertEquals(listOf(AgentRoute.pane("p3")), path.ids)
        assertTrue("the page that goes is let go of", path.handOver == null)
        mac.say("u1", "user", text)
        frames(16, "in the transcript")
        mac.say("a1", "assistant", "On it. Reading the test first.")
        frames(24, "answered")
    }

    @Test fun inAWorktree() = page("new-wt") { start("Fix the flaky login test") }

    @Test fun ofSeveralLines() = page("new-lines", worktree = false) {
        start("First the list's layout, which is to stay where it is while the page goes up.\nThen the notes.")
    }

    @Test fun withMotionReduced() = page("new-still", still = true) {
        send("Fix the flaky login test")
        frames(1, "sent")
        // Its bubble is there; nothing flies or moves.
        assertTrue(t.flight.launch == null)
        frames(20, "still sent")
        made()
        frames(40, "made")
    }

    @Test fun madeBeforeTheWordsAreDown() = page("new-fast", worktree = false) {
        send("Fix the flaky login test")
        frames(5, "sent")
        made()
        frames(50, "made")
    }

    @Test fun failsAndIsTriedAgain() = page("new-fail") {
        send("Fix the flaky login test")
        frames(24, "sent")
        steps.trySend(WorktreeStep("repo", "alma"))
        steps.trySend(WorktreeStep("fail", "fatal: a branch named 'claude/3f2a' already exists"))
        frames(24, "failed")
        tap("Try again")
        frames(24, "tried again")
        made()
        frames(40, "made")
    }

    private companion object {
        /** dp a frame, at 60 a second. */
        const val LEAP = 24f
        /** The words cross the page to their bubble, all the way up it. */
        const val FLIGHT = 90f
    }
}
