package me.yetone.alma.agents

import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Rect
import java.util.concurrent.CopyOnWriteArrayList
import kotlinx.coroutines.cancelAndJoin
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.channels.ReceiveChannel
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.relay.RelayResponseHead
import me.yetone.alma.relay.SocketMessage
import me.yetone.alma.relay.TunnelBody
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertTrue
import org.junit.Test

/** A message sent to an agent is one bubble from the press of Send to its
 *  place in the transcript, by way of the agent's queue when it waits there
 *  (postmortem/629). (iOS: AlmaTests/SendMotionTests.swift.) */
class SendMotionTest {
    private class Mac : Backend {
        private val all = Channel<SocketMessage>(Channel.UNLIMITED)
        val opened = CopyOnWriteArrayList<String>()
        override val displayName = "Mac"
        override val isEncrypted = true
        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?) = HttpResponse(
            200, emptyMap(),
            """{"session_id":"s","page":{"start":0,"end":100,"items":[{"id":"u1","kind":"user","text":"Hello"},{"id":"a1","kind":"assistant","text":"Hi"}]}}""".toByteArray(),
        )
        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?): Pair<RelayResponseHead, TunnelBody> =
            throw UnsupportedOperationException()
        override suspend fun socket(path: String): BackendSocket {
            opened.add(path)
            return object : BackendSocket {
                override val messages: ReceiveChannel<SocketMessage> = all
                override suspend fun send(text: String) {}
                override suspend fun close() {}
            }
        }
        override suspend fun shutdown() {}

        private var end = 1000
        fun say(id: String, text: String) {
            end += 100
            val item = JsonValue.of("id" to id, "kind" to "user", "text" to text)
            push(JsonValue.of("type" to "items", "end" to end, "items" to listOf(item)))
        }
        fun queue(vararg all: Pair<String, String>) =
            push(JsonValue.of("type" to "queued", "queued" to all.map { JsonValue.of("id" to it.first, "text" to it.second) }))
        private fun push(json: JsonValue) { all.trySend(SocketMessage.Text(json.encoded().decodeToString())) }
    }

    private suspend fun wait(ms: Long = 5_000, done: () -> Boolean) {
        val limit = System.currentTimeMillis() + ms
        while (!done() && System.currentTimeMillis() < limit) delay(5)
    }

    /** p3's chat, open and read. */
    private fun chat(body: suspend (AgentChatModel, Mac) -> Unit) = runBlocking {
        val mac = Mac()
        val model = AgentChatModel("p3")
        // One thread for all of it, as in the app.
        val runs = listOf(
            launch { model.run(mac) },
            // As the page does with each `unsettled`.
            launch { while (true) if (model.unsettled != null) model.settleQueued() else delay(5) },
        )
        wait { model.phase == AgentChatModel.Phase.Ready && mac.opened.isNotEmpty() }
        assertEquals(AgentChatModel.Phase.Ready, model.phase)
        try { body(model, mac) } finally { runs.forEach { it.cancelAndJoin() } }
    }

    private fun rows(m: AgentChatModel) = AgentRow.rows(AgentChatGroup.grouping(m.items), m.chatSending, m.sentAs)
    private fun keys(m: AgentChatModel) = m.chips.map { it.key }

    @Test fun theRowIsTheSameOnceTheTranscriptHasIt() = chat { model, mac ->
        val sent = model.send("Move it up a line")
        assertEquals(sent, rows(model).last().key)
        assertTrue(rows(model).last().sending)
        val count = rows(model).size
        mac.say("u9", "Move it up a line")
        wait { model.items.last().id == "u9" }
        assertTrue(model.sending.isEmpty())
        assertEquals(count, rows(model).size)
        assertEquals("the row it was shown in is the row it stays in", sent, rows(model).last().key)
        assertFalse(rows(model).last().sending)
        assertTrue(rows(model).last().fromHere)
        assertEquals("jumps, marks and the rail go by the transcript's id", "u9", rows(model).last().group.id)
    }

    /** The bar over the composer counts from the message that set the agent to
     *  work, though the transcript has only the one before. */
    @Test fun theTurnCountsFromTheMessageOnItsWay() = chat { model, _ ->
        val pressed = java.time.Instant.now()
        model.send("Move it up a line")
        model.setWorking(true)
        val asked = model.turnAsked!!
        assertFalse(asked.isBefore(pressed))
        // One sent to it at work doesn't start the count again.
        delay(20)
        model.send("Then the release notes")
        assertEquals(asked, model.turnAsked)
    }

    @Test fun intoTheQueueAndOutOfItAsOne() = chat { model, mac ->
        val sent = model.send("Then the release notes")
        assertTrue("nothing waits: it is a message of the chat until the agent says otherwise", model.waiting.isEmpty())
        mac.queue("q1" to "Then the release notes")
        wait { model.queued.isNotEmpty() }
        assertTrue(model.sending.isEmpty())
        assertEquals(listOf(sent), keys(model))

        // The transcript has it while the queue still does.
        mac.say("u9", "Then the release notes")
        wait { model.items.last().id == "u9" }
        assertTrue("never in both places at once", model.waiting.isEmpty())
        assertEquals(sent, rows(model).last().key)
        // Said again by the Mac before it lets go, and then not.
        mac.queue("q1" to "Then the release notes")
        delay(100)
        assertTrue(model.waiting.isEmpty())
        mac.queue()
        delay(100)
        // The same words again are another message.
        mac.queue("q2" to "Then the release notes")
        wait { model.waiting.isNotEmpty() }
        assertEquals(listOf("q2"), model.waiting.map { it.id })
    }

    /** With one waiting already, the next is a chip under it at once: it went
     *  into the chat, then out of it into the queue half a second later. */
    @Test fun theNextJoinsThoseThatWaitAtOnce() = chat { model, mac ->
        mac.queue("q1" to "First")
        wait { model.queued.isNotEmpty() }
        val sent = model.send("Second")
        assertEquals(listOf("q1", sent), model.waiting.map { it.id })
        assertTrue(model.chatSending.isEmpty())
        mac.queue("q1" to "First", "q2" to "Second")
        wait { model.sending.isEmpty() }
        assertEquals("the same chip", listOf("q1", sent), keys(model))
        assertTrue(model.asChip.isEmpty())
        // A picture and a command are not lines of the queue.
        for (text in listOf("/tmp/a.png look", "/compact")) {
            val other = model.send(text)
            assertEquals(text, listOf(other), model.chatSending.map { it.id })
            model.unsend(other)
        }
        val back = model.send("Third")
        assertEquals(3, model.waiting.size)
        model.unsend(back)
        assertEquals("one that never left goes from where it was shown", 2, model.waiting.size)
        assertTrue(model.asChip.isEmpty())
    }

    /** Edit: what waits stays on the page until its words are here, and the
     *  queue, said once more by a computer that lags, doesn't bring it back. */
    @Test fun takenBackItStaysUntilTheWordsAreHere() = chat { model, mac ->
        mac.queue("q1" to "One", "q2" to "Two")
        wait { model.queued.size == 2 }
        model.takeBack()
        mac.queue()
        delay(900)
        assertEquals("nowhere else yet", listOf("q1", "q2"), model.waiting.map { it.id })
        model.tookBack(true)
        assertTrue(model.waiting.isEmpty())

        mac.queue("q2" to "Two")
        wait { model.queued.isNotEmpty() }
        model.takeBack()
        model.tookBack(true)
        assertTrue("the computer still has it waiting", model.waiting.isEmpty())
        mac.queue("q2" to "Two")
        delay(100)
        assertTrue(model.waiting.isEmpty())
        // Sent again as it was, it waits again.
        mac.queue()
        mac.queue("q3" to "Two")
        wait { model.waiting.isNotEmpty() }
        assertEquals(listOf("q3"), model.waiting.map { it.id })
    }

    /** The agent took it in meanwhile: it goes as it always does. */
    @Test fun notTakenBackTheQueueIsAsTheComputerSays() = chat { model, mac ->
        mac.queue("q1" to "One")
        wait { model.queued.isNotEmpty() }
        model.takeBack()
        mac.queue()
        delay(100)
        model.tookBack(false)
        mac.say("u9", "One")
        wait { model.items.last().id == "u9" }
        assertTrue(model.waiting.isEmpty())
        assertEquals("q1", rows(model).last().key)
    }

    /** agy's queue ids count from the front: the ones behind get others as the
     *  first leaves. They are the same chips all the same. */
    @Test fun idsThatShiftKeepTheirChips() = chat { model, mac ->
        mac.queue("a-0" to "One", "a-1" to "Two")
        wait { model.queued.size == 2 }
        mac.say("u9", "One")
        wait { model.items.last().id == "u9" }
        assertEquals(listOf("Two"), model.waiting.map { it.text })
        mac.queue("a-0" to "Two")
        wait { model.queued.firstOrNull()?.id == "a-0" }
        assertEquals(listOf("a-1"), keys(model))
    }

    /** Claude Code writes that the message left its queue some milliseconds
     *  before the message itself, and a read can come between the two: it is
     *  still the chip it was, and sets out from there once the transcript has it. */
    @Test fun theQueueLetsGoBeforeTheTranscriptHasIt() = chat { model, mac ->
        mac.queue("q1" to "One", "q2" to "Two")
        wait { model.queued.size == 2 }
        mac.queue("q2" to "Two")
        wait { model.queued.firstOrNull()?.id != "q1" }
        assertEquals("the same two, in their places", listOf("q1", "q2"), keys(model))
        mac.say("u9", "One")
        wait { model.items.last().id == "u9" }
        assertEquals(listOf("q2"), model.waiting.map { it.id })
        assertEquals("q1", rows(model).last().key)
    }

    /** Taken back rather than taken in: it goes, a moment later. */
    @Test fun whatTheQueueDropsGoes() = chat { model, mac ->
        mac.queue("q1" to "One")
        wait { model.queued.isNotEmpty() }
        mac.queue()
        wait { model.queued.firstOrNull()?.id != "q1" }
        assertEquals(1, model.queued.size)
        wait(2_000) { model.queued.isEmpty() }
        assertTrue(model.queued.isEmpty())
        assertTrue(model.sentAs.isEmpty())
    }

    /** Two that waited are taken in as one message with both in it. */
    @Test fun severalTakenInAsOne() = chat { model, mac ->
        mac.queue("q1" to "One", "q2" to "Two")
        wait { model.queued.size == 2 }
        mac.queue()
        wait { model.queued.firstOrNull()?.id != "q1" }
        mac.say("u9", "One\nTwo")
        wait { model.items.last().id == "u9" }
        assertTrue(model.waiting.isEmpty())
        assertEquals("q1", rows(model).last().key)
    }

    /** agy gives the next message the id the last one had. Two rows with one
     *  key close the app. */
    @Test fun anIdUsedAgainIsAnotherMessage() = chat { model, mac ->
        mac.queue("a-0" to "One")
        wait { model.queued.isNotEmpty() }
        mac.say("u9", "One")
        wait { model.items.last().id == "u9" }
        mac.queue()
        mac.queue("a-0" to "Two")
        wait { model.waiting.isNotEmpty() }
        assertEquals("a-0", rows(model).last().key)
        assertNotEquals("a-0", keys(model).first())
    }

    private fun q(vararg all: Pair<String, String>) = all.map { HerdrQueuedMessage(it.first, it.second) }

    @Test fun whichOfTheQueueIsWhich() {
        assertEquals("by its words before its id", mapOf(0 to 1), herdrPaired(q("a" to "One", "b" to "Two"), q("a" to "Two")))
        assertEquals("said another way", mapOf(0 to 0), herdrPaired(q("a" to "One"), q("a" to "One and more")))
        assertEquals("one just sent isn't one that waited", emptyMap<Int, Int>(), herdrPaired(q("a" to "One"), q("a" to "Two"), listOf("Two")))
        assertEquals(mapOf(0 to 1, 1 to 0), herdrPaired(q("a" to "go on", "b" to "go on"), q("b" to "go on", "a" to "go on")))
    }

    @Test fun whatTheTranscriptTookIsHiddenForAMoment() {
        fun words(vararg w: String) = w.mapIndexed { i, t -> HerdrQueuedMessage("$i", t) }
        fun shown(list: List<HerdrQueuedMessage>, taken: List<HerdrTakenIn>, at: Long = 0) = herdrUntaken(list, taken, at).first.map { it.id }
        val one = listOf(HerdrTakenIn("go on", 1, 1000))
        assertEquals(listOf("1"), shown(words("go on", "next"), one))
        assertEquals(listOf("0"), shown(words("next"), one))
        assertEquals("still there a second on: said again", listOf("0"), shown(words("go on"), one, at = 1000))
        // "go on" twice, one of them taken: one is left, before the queue lets go and after.
        val two = listOf(HerdrTakenIn("go on", 2, 1000))
        assertEquals(listOf("1"), shown(words("go on", "go on"), two))
        assertEquals(listOf("0"), shown(words("go on"), two))
        // Both taken, one after the other.
        val both = two + HerdrTakenIn("go on", 1, 1000)
        assertEquals(emptyList<String>(), shown(words("go on", "go on"), both))
        assertEquals(emptyList<String>(), shown(words("go on"), both))
    }

    // The rows

    private fun item(id: String, text: String = id) = HerdrChatItem(
        id = id, kind = HerdrChatItem.Kind.User, text = text, images = emptyList(), tool = null, queued = false,
    )
    private fun row(key: String) = AgentRow(key, AgentChatGroup(listOf(item(key))), false)
    private fun rows(vararg keys: String) = keys.map(::row)

    @Test fun noTwoRowsHaveOneKey() {
        val groups = listOf("u1", "s", "u2", "u1").map { AgentChatGroup(listOf(item(it))) }
        val all = AgentRow.rows(groups, listOf(item("s"), item("s")), mapOf("u1" to "s", "u2" to "s"))
        assertEquals(6, all.size)
        assertEquals(6, all.map { it.key }.toSet().size)
        assertEquals("s", all.first().key)
    }

    @Test fun whatWentStaysWhileItGoes() {
        fun chip(k: String) = QueuedChip(k, k)
        val before = listOf("a", "b", "c").map { StackChip(chip(it), going = false) }
        val now = stackChips(before, listOf(chip("a"), chip("c"))) { false }
        assertEquals(listOf("a", "b", "c"), now.map { it.chip.key })
        assertEquals(listOf(false, true, false), now.map { it.going })
        assertEquals("one that left as a bubble is gone", listOf("a", "c"), stackChips(before, listOf(chip("a"), chip("c"))) { it == "b" }.map { it.chip.key })
        assertEquals("back again it is one chip", listOf(false, false, false), stackChips(now, before.map { it.chip }) { false }.map { it.going })
    }

    // The way between

    private val shape = BubbleHandover.Shape(1f)

    @Test fun theBubbleArrivesWhereTheOtherIs() {
        val chip = BubbleHandover.Look.of(Rect(200f, 600f, 350f, 634f), BubbleHandover.Place.Queue, shape)
        val row = Rect(180f, 500f, 370f, 542f)
        val there = chip.going(row, BubbleHandover.Place.Chat, 0f, 1f, shape)
        assertEquals(row, there.box)
        assertEquals(0f, there.chip)
        assertEquals(row.width - 28, there.bubbleWords)
        assertEquals("and starts where it was", chip.box, chip.going(row, BubbleHandover.Place.Chat, 0f, 0f, shape).box)
        // The page still has 60 to go up: aimed at where the row will be.
        assertEquals(565f + 0f, chip.going(row.translate(0f, 60f), BubbleHandover.Place.Chat, 60f, 0.5f, shape).box.top, 0.01f)
    }

    @Test fun theWayBackEndsAsTheFieldHasTheWords() {
        val field = BubbleHandover.End(Rect(64f, 700f, 314f, 722f), scrolled = 40f)
        for ((place, box) in listOf(BubbleHandover.Place.Chat to Rect(180f, 500f, 370f, 542f), BubbleHandover.Place.Queue to Rect(200f, 600f, 350f, 634f))) {
            val look = BubbleHandover.Look.of(box, place, shape)
            val set = look.back(field, 0f, shape)
            assertEquals("it starts where it was", box, set.box)
            assertEquals(shape.inset(place), set.inset(shape))
            assertEquals(1f, set.filled)
            val there = look.back(field, 1f, shape)
            assertEquals(field.box, there.box)
            assertEquals(Offset.Zero, there.inset(shape))
            assertEquals(1f, there.bare)
            assertEquals(0f, there.chip)
            assertEquals(0f, there.filled)
            assertEquals(40f, there.scrolled)
            // Down first, then over; the pill gone before the words are there.
            val half = look.back(field, 0.5f, shape)
            assertTrue((box.left - half.box.left) / (box.left - field.box.left) < 0.3f)
            assertTrue(look.back(field, 0.8f, shape).filled < 0.1f)
        }
    }

    @Test fun theClockWaitsForTheRowAndNeverHangs() {
        val clock = BubbleHandoverClock()
        var now = 10_000_000_000L
        val frame = 16_666_667L
        assertEquals(BubbleHandoverClock.Time(0f, 1f), clock.tick(now, false))
        now += frame
        assertEquals("it sets out from rest", 0f, clock.tick(now, true).p, 0.001f)
        var last = 0f
        var frames = 0
        while (last < 1f && frames < 200) {
            now += frame
            val p = clock.tick(now, true).p
            assertTrue(p > last)
            assertTrue("no frame carries it a fifth of the way", p - last < 0.2f)
            last = p
            frames += 1
        }
        assertTrue("$frames frames", frames / 60.0 < 0.45)

        val lost = BubbleHandoverClock()
        var alpha = 1f
        for (i in 0 until 20) alpha = lost.tick(i * frame + 1, false).alpha
        assertEquals("no row to go to: it goes out", 0f, alpha)
    }

    // The page

    @Test fun whatBecameOfTheEnd() {
        fun change(a: List<AgentRow>, b: List<AgentRow>) = AgentEndGlide.change(a, b)
        assertEquals(AgentEndGlide.Change.None, change(rows("a", "b"), rows("a", "b")))
        assertEquals("a page read in above", AgentEndGlide.Change.None, change(rows("a", "b"), rows("x", "a", "b")))
        assertEquals(AgentEndGlide.Change.Came("b"), change(rows("a", "b"), rows("a", "b", "c", "d")))
        assertEquals(AgentEndGlide.Change.Went("a"), change(rows("a", "b"), rows("a")))
        assertEquals(AgentEndGlide.Change.Other, change(rows("a", "b"), rows("c", "d")))
        assertEquals(AgentEndGlide.Change.Other, change(emptyList(), rows("a")))
        assertEquals(AgentEndGlide.Change.Other, change(rows("a"), emptyList()))
    }

    @Test fun thePageGlidesDownAsItDoesUp() {
        for (dt in listOf(1 / 60f, 1 / 120f)) {
            var up = 52f to 0f
            var down = -52f to 0f
            var time = 0f
            while (up.first != 0f && time < 2f) {
                val was = up.first
                up = AgentEndGlide.step(up.first, up.second, dt)
                down = AgentEndGlide.step(down.first, down.second, dt)
                assertTrue("never past its end", up.first >= 0f && up.first <= was)
                assertTrue("no leap", was - up.first < 52 * 0.2f)
                assertEquals(-up.first, down.first, 0.001f)
                time += dt
            }
            assertTrue("$time s", time in 0.15f..0.45f)
        }
    }
}
