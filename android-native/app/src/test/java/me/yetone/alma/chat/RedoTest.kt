package me.yetone.alma.chat

import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertSame
import org.junit.Test

/** What a retry or an edit takes off the screen, and what it leaves
 *  (postmortem/803). The chat itself, press to end of turn, is
 *  androidTest's RedoFlowTest. (iOS: AlmaTests/RedoTests.swift.) */
class RedoTest {
    private fun message(id: String) = ChatMessage.from(JsonValue.parse(
        """{"id":"$id","createdAt":"2026-12-30T00:00:00Z","metadata":{},
           "message":{"role":"${if (id.startsWith("u")) "user" else "assistant"}","parts":[{"type":"text","text":"$id"}]}}""",
    )!!)!!
    private fun list(ids: String) = ids.split(" ").map(::message)
    private fun Redo.shows(ids: String) = shown(list(ids)).joinToString(" ") { it.id }

    private val talk = "u1 a1 u2 a2 u3 a3"

    @Test fun aRetryTakesTheReplyAndWhatFollows() {
        val r = Redo("a2").holding(list(talk))
        assertEquals("u1 a1 u2", r.shows(talk))
    }

    @Test fun anEditKeepsTheMessageItChanges() {
        val r = Redo("u2", after = true).holding(list(talk))
        assertEquals("u1 a1 u2", r.shows(talk))
    }

    /** By what was there at the press, not by place: a reply that comes
     *  without its slot lands after the hidden ones. */
    @Test fun whatComesLaterShows() {
        val r = Redo("a2").holding(list(talk))
        assertEquals("u1 a1 u2 a9", r.shows("$talk a9"))
        assertEquals("u1 a1 u2 a9", r.shows("u1 a1 u2 a9"))
        assertEquals("held once: a later list doesn't add to it", r, r.holding(list("$talk a9")))
    }

    /** The server says what a turn replaces before the messages are read. */
    @Test fun itWaitsForTheListToHaveTheMessage() {
        val r = Redo("a2")
        val rows = list("u1 a1")
        assertSame("nothing to hide: the same list, so the page isn't drawn again", rows, r.shown(rows))
        assertEquals(r, r.holding(rows))
        assertEquals("u1 a1 u2", r.holding(list(talk)).shows(talk))
    }

    @Test fun whatTheSnapshotSaysOfAThread() {
        val s = JsonValue.parse("""{"ids":["t1","t2"],"replacing":{"t1":"a2","t3":""}}""")!!
        assertEquals("a2", Redo.replaced("t1", s))
        assertNull("a plain turn", Redo.replaced("t2", s))
        assertNull(Redo.replaced("t3", s))
        assertNull("a server from before it said so", Redo.replaced("t1", JsonValue.parse("""{"ids":["t1"]}""")!!))
    }
}
