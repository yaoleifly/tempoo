package me.yetone.alma.threads

import me.yetone.alma.chat.ChatThread
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.KeyValue
import me.yetone.alma.support.PairingScoped
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import java.time.Instant

/** iOS NewRepliesTests: a reply that ends while its chat is closed waits
 *  under New Replies until read, kept per computer. */
class NewRepliesTest {
    private class Memory : KeyValue {
        val map = HashMap<String, String>()
        override fun get(key: String) = map[key]
        override fun set(key: String, value: String?) { if (value == null) map.remove(key) else map[key] = value }
        override fun contains(key: String) = map.containsKey(key)
    }

    private lateinit var mem: Memory
    private lateinit var saved: KeyValue
    private var clock = Instant.ofEpochSecond(1_800_000_000)

    @Before fun swap() { saved = PairingScoped.store; mem = Memory(); PairingScoped.store = mem }
    @After fun restore() { PairingScoped.store = saved }

    private fun replies(ids: List<String>, mac: String? = "mac-a") = NewReplies({ mac }, { ids.toSet() }, { clock })

    private fun t(id: String, generating: Boolean = false) = ChatThread.from(JsonValue.of(
        "id" to id, "title" to "Chat $id", "isGenerating" to generating,
        "createdAt" to "2027-01-15T08:00:00Z", "updatedAt" to "2027-01-15T08:00:00Z",
    ))!!

    /** A reply's push lands with the app closed, maybe from a computer not
     *  on screen: it waits under that computer's New Replies. */
    @Test fun aPushedReplyWaitsUnderItsOwnComputer() {
        val read = mutableListOf<String>()
        val r = NewReplies({ "mac-a" }, { setOf("a", "b") }, { clock }, onRead = { read += it })
        r.noteRemote("a", forPairing = "mac-a", visibleId = null)
        assertNotNull(r.unseen["a"])
        r.noteRemote("b", forPairing = "mac-a", visibleId = "b")
        assertNull("its chat is on screen", r.unseen["b"])

        r.noteRemote("x", forPairing = "mac-b", visibleId = null)
        assertNull("another computer's chat stays off this list", r.unseen["x"])
        val other = replies(listOf("x"), mac = "mac-b")
        other.load()
        assertNotNull(other.unseen["x"])

        r.markSeen("a")
        r.markSeen("b")
        assertEquals("reading takes the notification away, read or not", listOf("a", "b"), read)
    }

    /** The count beside a chat's back button names only chats New Replies
     *  can show; one deleted since is dropped from what's kept too
     *  (Discord: Been, "这标记 ·3 … 怎么找都找不回去"). */
    /** Read on another device (Discord: Been): thread_read clears it at
     *  once, and readAt clears one read while the app was away. */
    @Test fun aReplyReadElsewhereIsNotNew() {
        val inView = mutableListOf<String>()
        val r = NewReplies({ "mac-a" }, { setOf("a", "b", "c") }, { clock }, onEndedInView = { inView += it })
        r.noteEnded("a", visibleId = null)
        r.readElsewhere("a")
        assertNull(r.unseen["a"])
        r.noteEnded("a", visibleId = "a")
        assertEquals("a reply ended on screen is read there", listOf("a"), inView)

        r.noteEnded("b", visibleId = null)
        r.noteEnded("c", visibleId = null)
        fun read(id: String, at: Instant) = ChatThread.from(JsonValue.of(
            "id" to id, "title" to id, "createdAt" to "2027-01-15T08:00:00Z", "updatedAt" to "2027-01-15T08:00:00Z",
            "metadata" to JsonValue.of("readAt" to at.toEpochMilli().toDouble()),
        ))!!
        r.applyReadAt(listOf(read("b", clock.plusSeconds(60)), read("c", clock.minusSeconds(60))))
        assertNull("read after it ended", r.unseen["b"])
        assertNotNull("read before it ended", r.unseen["c"])
        assertTrue(replies(listOf("b", "c")).also { it.load() }.unseen.keys == setOf("c"))
    }

    @Test fun onlyChatsTheListCanShowCount() {
        val r = replies(listOf("a", "b", "gone"))
        r.noteEnded("a", visibleId = null)
        r.noteEnded("b", visibleId = null)
        r.noteEnded("gone", visibleId = null)
        assertEquals(listOf("a"), NewReplies.section(listOf(t("a"), t("b", generating = true)), r.unseen, searching = false).map { it.id })

        val later = replies(listOf("a", "b"))
        later.load()
        assertNull(later.unseen["gone"])
        val again = replies(emptyList())
        again.load()
        assertNull("a deleted chat is dropped from what's kept", again.unseen["gone"])
        assertNotNull("one running again still waits", again.unseen["b"])
    }

    @Test fun aReplyEndedWhileClosedWaitsUntilRead() {
        val r = replies(listOf("a", "b"))
        r.noteEnded("a", visibleId = null)
        assertNotNull(r.unseen["a"])
        assertNull(r.unseen["b"])

        // Another launch still has it: it's kept per computer.
        val again = replies(listOf("a", "b"))
        again.load()
        assertNotNull(again.unseen["a"])
        // ...and only for that computer.
        val other = replies(listOf("a", "b"), mac = "mac-b")
        other.load()
        assertTrue(other.unseen.isEmpty())

        r.markSeen("a")
        assertTrue(r.unseen.isEmpty())
        val third = replies(listOf("a"))
        third.load()
        assertTrue("reading it clears what's kept too", third.unseen.isEmpty())
    }

    @Test fun aReplyOnScreenIsNotNew() {
        val r = replies(listOf("a"))
        r.noteEnded("a", visibleId = "a")
        assertTrue(r.unseen.isEmpty())
    }

    @Test fun aDeletedChatIsDroppedOnLoad() {
        replies(listOf("a", "gone")).noteEnded("gone", null)
        val again = replies(listOf("a"))
        again.load()
        assertTrue(again.unseen.isEmpty())
    }

    @Test fun storedAsIosKeepsItsLaterList() {
        val r = replies(listOf("b", "a"))
        r.noteEnded("b", null)
        clock = clock.plusSeconds(60)
        r.noteEnded("a", null)
        assertEquals("a\t1800000060\nb\t1800000000", mem.map["threads.unseen.mac-a"])
        assertEquals(mapOf("a" to Instant.ofEpochSecond(1_800_000_060), "b" to Instant.ofEpochSecond(1_800_000_000)), NewReplies.decode(mem.map["threads.unseen.mac-a"]!!))
        assertTrue(NewReplies.decode("junk\n\tx\n").isEmpty())
    }

    @Test fun aSnapshotCountsOnlyWhatStoppedSinceTheLast() {
        val r = replies(listOf("a", "b", "c"))
        // The first snapshot after the link came up is a first look.
        r.snapshot(before = setOf("a"), next = setOf("b"), visibleId = null)
        assertTrue(r.unseen.isEmpty())
        r.snapshot(before = setOf("b", "c"), next = setOf("c"), visibleId = null)
        assertEquals(setOf("b"), r.unseen.keys)
        // A dropped link: what ran meanwhile is unknown again.
        r.disconnected()
        r.snapshot(before = setOf("c"), next = emptySet(), visibleId = null)
        assertEquals(setOf("b"), r.unseen.keys)
        // A turn that ends only counts if it was seen running.
        r.generatingOff("a", wasRunning = false, visibleId = null)
        assertEquals(setOf("b"), r.unseen.keys)
        r.generatingOff("a", wasRunning = true, visibleId = null)
        assertEquals(setOf("a", "b"), r.unseen.keys)
    }

    @Test fun leadChildSuppressedByDefaultPrunedAndOptInRestored() {
        var showLeadChildren = false
        val leadChildren = setOf("kid1", "kid2")
        val r = NewReplies(
            { "mac-a" },
            { setOf("lead", "kid1", "kid2", "regular") },
            { clock },
            shouldSuppress = { !showLeadChildren && it in leadChildren },
        )

        r.noteEnded("lead", visibleId = null)
        r.noteEnded("kid1", visibleId = null)
        r.noteEnded("regular", visibleId = null)
        assertEquals(setOf("lead", "regular"), r.unseen.keys)

        // Persisted legacy Lead child entries are dropped on load.
        mem.map["threads.unseen.mac-a"] = "kid1\t1800000000\nlead\t1800000000"
        r.load()
        assertEquals(setOf("lead"), r.unseen.keys)

        // Opt-in allows Lead children into New Replies.
        showLeadChildren = true
        r.noteEnded("kid1", visibleId = null)
        assertEquals(setOf("lead", "kid1"), r.unseen.keys)
        val list = listOf(t("lead"), t("kid1"))
        assertEquals(listOf("lead", "kid1"), NewReplies.section(list, r.unseen, searching = false).map { it.id })

        // Threads waiting on approval/question are excluded from New Replies.
        assertEquals(listOf("lead"), NewReplies.section(list, r.unseen, searching = false, excludeIds = setOf("kid1")).map { it.id })

        // Turning the toggle off prunes suppressed Lead children immediately.
        showLeadChildren = false
        r.pruneSuppressed()
        assertEquals(setOf("lead"), r.unseen.keys)
    }

    @Test fun anotherComputerStartsEmpty() {
        val r = replies(listOf("a"))
        r.noteEnded("a", null)
        r.reset()
        assertTrue(r.unseen.isEmpty())
    }

    @Test fun theSectionIsNewestFirst() {
        val a = t("a"); val b = t("b"); val c = t("c"); val running = t("r", generating = true)
        val unseen = mapOf("a" to Instant.ofEpochSecond(10), "b" to Instant.ofEpochSecond(20), "r" to Instant.ofEpochSecond(30))
        val all = listOf(a, b, c, running)
        assertEquals(listOf("b", "a"), NewReplies.section(all, unseen, searching = false).map { it.id })
        assertTrue("a search lists everything as one", NewReplies.section(all, unseen, searching = true).isEmpty())
    }
}
