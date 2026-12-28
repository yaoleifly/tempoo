package me.yetone.alma.agents

import android.graphics.Bitmap
import android.os.Handler
import android.os.Looper
import android.view.Choreographer
import androidx.activity.compose.setContent
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.test.hasContentDescription
import androidx.compose.ui.test.hasSetTextAction
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.junit4.createEmptyComposeRule
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performTextReplacement
import androidx.test.core.app.ActivityScenario
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import java.io.File
import java.util.concurrent.CountDownLatch
import kotlin.math.abs
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.channels.Channel
import me.yetone.alma.app.AlmaActivity
import me.yetone.alma.app.AppModel
import me.yetone.alma.app.LocalApp
import me.yetone.alma.design.LocalReduceMotion
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.relay.SocketMessage
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith

/** What another test left written in p3's box (a message that didn't go is
 *  put back there, and the box is kept) would be in it as the page opens. */
internal fun emptyBox(agents: AgentsModel) = InstrumentationRegistry.getInstrumentation().runOnMainSync {
    AgentComposerDrafts.save(agents.pairingId, "p3", "", emptyList())
}

/** The dev page's Mac, whose p3 says what the test has it say. */
internal class SayingMac(private val said: List<JsonValue>) : Backend {
    // Not `by`: its own get and post would go past what is below.
    private val base = DevHerdrFixture.Offline("Mac mini")
    override val displayName = base.displayName
    override val isEncrypted = false
    override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?) = base.stream(method, path, headers, body)
    override suspend fun shutdown() {}
    private val all = Channel<SocketMessage>(Channel.UNLIMITED)
    @Volatile var opened = false
    /** The agent gets nothing: what is sent is refused once this is done. */
    @Volatile var refusal: CompletableDeferred<Unit>? = null
    private var end = 4000
    override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse = when {
        path.startsWith("/api/herdr/chat") -> ok(JsonValue.of("session_id" to "s", "page" to JsonValue.of("start" to 0, "end" to end, "items" to said)))
        path == "/api/herdr/rpc" -> {
            val no = refusal.takeIf { body?.decodeToString()?.contains("agent.prompt") == true }
            no?.await()
            ok(if (no != null) JsonValue.of("error" to JsonValue.of("message" to "No such pane", "code" to "gone"))
                else JsonValue.of("result" to JsonValue.of("ok" to true)))
        }
        else -> base.request(method, path, headers, body)
    }
    private fun ok(j: JsonValue) = HttpResponse(200, mapOf("content-type" to "application/json"), j.encoded())
    override suspend fun socket(path: String): BackendSocket {
        if (!path.startsWith("/ws/herdr/chat")) return base.socket(path)
        opened = true
        return object : BackendSocket {
            override val messages = all
            override suspend fun send(text: String) {}
            override suspend fun close() {}
        }
    }
    fun say(id: String, kind: String, text: String) {
        end += 10
        push(JsonValue.of("type" to "items", "end" to end, "items" to listOf(JsonValue.of("id" to id, "kind" to kind, "text" to text))))
    }
    fun queue(vararg q: Pair<String, String>) =
        push(JsonValue.of("type" to "queued", "queued" to q.map { JsonValue.of("id" to it.first, "text" to it.second) }))
    private fun push(j: JsonValue) { all.trySend(SocketMessage.Text(j.encoded().decodeToString())) }
}

/** A message sent to an agent, a frame at a time, from the press of Send to
 *  its row in the transcript and by way of the queue (postmortem/629): in
 *  every frame it is on the page once, and it never leaps.
 *  With `-e shots 1` the frames are kept in send-frames/. */
@RunWith(AndroidJUnit4::class)
class SendMotionFramesTest {
    @get:Rule val rule = createEmptyComposeRule()

    /** Where a message is on the page in one frame, and who draws it. */
    private data class Seen(val by: String, val box: Rect)

    private inner class Page(val mac: SayingMac, val model: AgentChatModel, val name: String, val still: Boolean) {
        val density = InstrumentationRegistry.getInstrumentation().targetContext.resources.displayMetrics.density
        private val main = Handler(Looper.getMainLooper())
        private val trace = StringBuilder("frame,event,key,by,left,top,right,bottom\n")
        private val shots = InstrumentationRegistry.getArguments().getString("shots") == "1"
        private val dir = InstrumentationRegistry.getInstrumentation().targetContext.getExternalFilesDir("send-frames")!!
        private var n = 0
        private var event = ""
        var leap = LEAP
        /** Each message followed, by its key, and where it was. */
        private val last = LinkedHashMap<String, Seen?>()
        private val wrong = ArrayList<String>()
        /** With motion reduced: where each has stood, by what happened. */
        private val stood = LinkedHashMap<String, LinkedHashSet<Int>>()

        private fun <R> onMain(body: () -> R): R {
            var r: Result<R>? = null
            InstrumentationRegistry.getInstrumentation().runOnMainSync { r = runCatching(body) }
            return r!!.getOrThrow()
        }

        /** What is seen of [key]: none, one, or (wrongly) more. */
        private fun seen(key: String): List<Seen> {
            val out = ArrayList<Seen>()
            val chat = BubbleHandover.Spot(BubbleHandover.Place.Chat, key)
            val chip = BubbleHandover.Spot(BubbleHandover.Place.Queue, key)
            val flying = model.flight.hides(key)
            if (flying) model.flight.drawn?.let { out += Seen("flight", it.box) }
            val field = BubbleHandover.Spot(BubbleHandover.Place.Field, key)
            for (s in listOf(chat, chip, field)) model.handover.lookGoing(s)?.let { out += Seen("move", it.box) }
            val inChat = AgentRow.rows(AgentChatGroup.grouping(model.items), model.chatSending, model.sentAs).any { it.key == key }
            if (inChat && !flying && !model.handover.hides(chat)) model.handover.frame(chat)?.let { out += Seen("row", it) }
            if (!inChat && !flying && !model.handover.hides(chip) && key !in model.handover.left) model.handover.frame(chip)?.let { out += Seen("chip", it) }
            // Back where it was written.
            if (model.sending.none { it.id == key } && !model.handover.hides(field)) said[key]?.let { model.handover.field?.invoke(it) }?.let { out += Seen("field", it.box) }
            // The row going out, until the field has the words.
            if (out.isEmpty()) model.handover.goingOut.firstOrNull()?.let { out += Seen("ghost", Rect(it.at, Size(it.layer.size.width.toFloat(), it.layer.size.height.toFloat()))) }
            return out
        }

        fun follow(key: String) { last[key] = null }

        /** Who drew [key] last. */
        fun where(key: String): String? = last[key]?.by

        fun frames(count: Int, what: String) {
            event = what
            repeat(count) { frame() }
        }

        private fun frame() {
            rule.mainClock.advanceTimeByFrame()
            // Laid out and drawn.
            val drawn = CountDownLatch(1)
            main.post { Choreographer.getInstance().postFrameCallback { main.post { drawn.countDown() } } }
            drawn.await()
            n += 1
            var now = onMain { last.keys.associateWith(::seen) }
            // A row nothing moves to says nothing of where it is.
            if (still) now = now.mapValues { (key, all) ->
                all.ifEmpty { rule.onAllNodes(hasText(said[key]!!) and !hasSetTextAction()).fetchSemanticsNodes().map { Seen("row", it.boundsInWindow) }.filter { it.box.height > 1f } }
            }
            for ((key, all) in now) {
                all.forEach { trace.append("$n,$event,${key.takeLast(4)},${it.by},${it.box.left},${it.box.top},${it.box.right},${it.box.bottom}\n") }
                val was = last[key]
                val one = all.singleOrNull()
                if (all.size != 1) wrong += "$event, frame $n: ${key.takeLast(4)} is drawn ${all.size} times ${all.map { it.by }}"
                if (still) {
                    if (one != null && one.by != "ghost") stood.getOrPut("$event, ${key.takeLast(4)}") { LinkedHashSet() } += one.box.bottom.toInt()
                    if (all.any { it.by == "flight" || it.by == "move" }) wrong += "$event, frame $n: ${key.takeLast(4)} moves with motion reduced"
                } else if (was != null && one != null && was.by != "ghost" && one.by != "ghost") {
                    // By its foot and its right edge, which every form of it
                    // has; words still in flight are as wide as the field at
                    // first, and go by where they start.
                    val flies = was.by == "flight" && one.by == "flight"
                    val dy = abs(one.box.bottom - was.box.bottom) / density
                    val dx = (if (flies) abs(one.box.left - was.box.left) else abs(one.box.right - was.box.right)) / density
                    val far = if (flies) FLIGHT else leap
                    if (dy > far || dx > far) wrong += "$event, frame $n: ${key.takeLast(4)} leaps ${dx.toInt()}, ${dy.toInt()} dp (${was.by} to ${one.by})"
                }
                last[key] = one ?: was
            }
            if (shots) {
                val b = InstrumentationRegistry.getInstrumentation().uiAutomation.takeScreenshot()
                val small = Bitmap.createScaledBitmap(b, b.width / 3, b.height / 3, true)
                File(dir, "$name-%04d-%s.jpg".format(n, event.replace(' ', '_'))).outputStream().use { small.compress(Bitmap.CompressFormat.JPEG, 85, it) }
            }
        }

        /** What each message says. */
        private val said = HashMap<String, String>()
        private var typed = ""

        fun type(text: String) {
            typed = text
            rule.mainClock.autoAdvance = true
            // What a test before this one left is the draft.
            rule.onNode(hasSetTextAction()).performTextReplacement(text)
            rule.waitForIdle()
            // The keyboard comes up in its own time.
            Thread.sleep(700)
            rule.waitForIdle()
            rule.mainClock.autoAdvance = false
            // Typing moves the page too, between two frames looked at.
            last.keys.forEach { last[it] = null }
        }

        /** Pressed; returns what the message is known by. */
        fun press(): String {
            val before = onMain { model.sending.map { it.id }.toSet() }
            rule.onNode(hasContentDescription("Send")).performClick()
            var id: String? = null
            for (i in 0 until 30) {
                id = onMain { model.sending.map { it.id }.firstOrNull { it !in before } }
                if (id != null) break
                rule.mainClock.advanceTimeByFrame()
            }
            follow(id ?: throw AssertionError("nothing was sent"))
            said[id] = typed
            return id
        }

        fun done() {
            File(dir, "$name.csv").writeText(trace.toString())
            // Where it was and where it is now, nothing between.
            stood.filter { it.value.size > 2 }.forEach { wrong += "${it.key} goes by ${it.value}" }
            assertEquals("${wrong.size} wrong:\n" + wrong.take(30).joinToString("\n"), 0, wrong.size)
        }
    }

    private fun page(name: String, said: List<JsonValue>, still: Boolean = false, body: Page.() -> Unit) {
        val mac = SayingMac(said)
        val app = AppModel()
        app.useBackendForTesting(mac, asBackend = true)
        val agents = AgentsModel(mac, CoroutineScope(SupervisorJob() + Dispatchers.Main))
        emptyBox(agents)
        ActivityScenario.launch(AlmaActivity::class.java).use { scenario ->
            scenario.onActivity { a ->
                agents.devShow(DevHerdrFixture.here())
                app.useAgentsForTesting(agents)
                a.setContent { CompositionLocalProvider(LocalApp provides app, LocalReduceMotion provides still) { AgentPaneView("p3") } }
            }
            rule.waitUntil(20_000) { mac.opened }
            if (said.isNotEmpty()) rule.waitUntil(20_000) { rule.onAllNodes(hasText("line 29", substring = true)).fetchSemanticsNodes().isNotEmpty() }
            // A chat just opened is still settling.
            Thread.sleep(1200)
            rule.waitForIdle()
            val p = Page(mac, agents.chatModel("p3"), name, still)
            p.body()
            p.done()
        }
    }

    private val long = (0 until 30).map { JsonValue.of("id" to "c$it", "kind" to (if (it % 6 == 0) "user" else "assistant"), "text" to "This is line $it of what was said before.") }

    @Test fun sentAtRest() = page("rest", long) {
        type("Move it up a line")
        press()
        frames(40, "sent")
        mac.say("u1", "user", "Move it up a line")
        frames(20, "in the transcript")
        mac.say("a1", "assistant", "On it. Reading the list's layout first.")
        frames(40, "answered")
    }

    @Test fun ofSeveralLines() = page("lines", long) {
        type("First the list's layout.\nThen the composer, which is to stay where it is while the page goes up under it.\nThen the notes.")
        press()
        frames(40, "sent")
        mac.say("u1", "user", "First the list's layout.\nThen the composer, which is to stay where it is while the page goes up under it.\nThen the notes.")
        frames(30, "in the transcript")
    }

    @Test fun theFirstOfAChat() = page("first", emptyList()) {
        type("Hello there")
        press()
        frames(40, "sent")
        mac.say("u1", "user", "Hello there")
        frames(20, "in the transcript")
        mac.say("a1", "assistant", "Hello.")
        frames(30, "answered")
    }

    @Test fun byWayOfTheQueue() = page("queue", long) { throughTheQueue() }

    @Test fun byWayOfTheQueueWithMotionReduced() = page("still", long, still = true) { throughTheQueue() }

    private fun Page.throughTheQueue() {
        type("Then the release notes")
        press()
        frames(30, "sent")
        mac.queue("q1" to "Then the release notes")
        frames(40, "waits")
        type("And the changelog")
        press()
        frames(40, "sent as the next")
        mac.queue("q1" to "Then the release notes", "q2" to "And the changelog")
        frames(20, "waits too")
        // The queue lets go a moment before the transcript has it.
        mac.queue("q2" to "And the changelog")
        frames(6, "let go")
        mac.say("u1", "user", "Then the release notes")
        frames(40, "taken in")
        // And the other way round.
        mac.say("u2", "user", "And the changelog")
        frames(4, "both have it")
        mac.queue()
        frames(40, "the last taken in")
        assertTrue(model.waiting.isEmpty())
    }

    /** The agent never got it: out of its bubble, back into the field. */
    @Test fun notSent() = page("notsent", long) { refused("Move it up a line") }

    @Test fun notSentOfSeveralLines() = page("notsentlines", long) {
        refused("First the list's layout.\nThen the composer, which is to stay where it is while the page goes up under it.\nThen the notes.")
    }

    /** Refused while its words are still on their way up. */
    @Test fun notSentAtOnce() = page("notsentatonce", long) { refused("Move it up a line", after = 7) }

    @Test fun notSentWithMotionReduced() = page("notsentstill", long, still = true) { refused("Move it up a line") }

    /** One that waits as a chip goes back from there. */
    @Test fun notSentToOneAtWork() = page("notsentchip", long) {
        type("Then the release notes")
        press()
        frames(30, "sent")
        mac.queue("q1" to "Then the release notes")
        frames(40, "waits")
        refused("And the changelog")
    }

    /** A bubble with more in it than words goes out where it is. */
    @Test fun notSentWithAPicture() = page("notsentpicture", long) {
        // It comes in with the page, and the page has all of its height to go.
        leap = 30f
        refused("/tmp/a.png Look at the list's end")
    }

    private fun Page.refused(text: String, after: Int = 40) {
        val no = CompletableDeferred<Unit>()
        mac.refusal = no
        type(text)
        val id = press()
        frames(after, "sent")
        no.complete(Unit)
        // Its answer comes by way of another thread.
        for (i in 0 until 60) {
            frames(1, "refused")
            if (model.sending.none { it.id == id }) break
        }
        assertTrue("still being sent", model.sending.none { it.id == id })
        frames(50, "refused")
        assertEquals("the words are in the field", "field", where(id))
        assertTrue(model.handover.goingOut.isEmpty() && model.handover.moves.isEmpty())
    }

    private companion object {
        /** dp a frame, at 60 a second. */
        const val LEAP = 24f
        /** The words cross the page to their bubble, the first of a chat all the way up it. */
        const val FLIGHT = 90f
    }
}
