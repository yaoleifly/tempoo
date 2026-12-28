package me.yetone.alma.agents

import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** Recaps Alma writes of an idle chat (AgentRecap.kt): the route's answer,
 *  where each one shows, and how often the chat asks. */
class HerdrRecapTest {
    private fun item(id: String, kind: HerdrChatItem.Kind, text: String = id) = HerdrChatItem(
        id = id, kind = kind, text = text, images = emptyList(),
        tool = if (kind == HerdrChatItem.Kind.Tool) HerdrToolCall.from(JsonValue.of("id" to "$id-k", "name" to "Bash", "done" to true, "input" to JsonValue.of("command" to "ls"))) else null,
        queued = false,
    )

    private val chat = listOf(
        item("u1", HerdrChatItem.Kind.User),
        item("t1", HerdrChatItem.Kind.Tool),
        item("t2", HerdrChatItem.Kind.Tool),
        item("a1", HerdrChatItem.Kind.Assistant),
        item("u2", HerdrChatItem.Kind.User),
        item("a2", HerdrChatItem.Kind.Assistant),
    )

    @Test fun parsesTheAnswer() {
        val got = HerdrRecaps.from(JsonValue.parse("""
            {"session_id": "s1", "made": true, "recaps": [
              {"id": "r1", "text": "  Where it stands.\n", "ask": " Fix the flicker ", "time": "2026-12-09T10:00:00Z", "after": "a1"},
              {"id": "r2", "text": "", "time": "2026-12-09T10:05:00Z", "after": "a2"},
              {"id": "r3", "text": "No anchor", "time": "2026-12-09T10:06:00Z"},
              {"id": "r4", "text": "No time", "ask": "", "after": "a2"}
            ]}
        """.trimIndent()))!!
        assertEquals("s1", got.session)
        assertEquals(listOf("r1", "r4"), got.recaps.map { it.id }) // empty text, no anchor: dropped
        assertEquals("Where it stands.", got.recaps[0].text)
        assertEquals(java.time.Instant.parse("2026-12-09T10:00:00Z"), got.recaps[0].time)
        assertNull(got.recaps[1].time)
        assertEquals(HerdrChatItem.Kind.Recap, got.recaps[0].asItem().kind)
        assertEquals("recap:r1", got.recaps[0].asItem().id)
        // What the user first asked; none found reads as an older computer's recap.
        assertEquals("Fix the flicker", got.recaps[0].asItem().ask)
        assertNull(got.recaps[1].ask)
    }

    @Test fun aReasonWithNoneIsAnEmptyList() {
        val got = HerdrRecaps.from(JsonValue.parse("""{"session_id": "s1", "recaps": [], "made": false, "reason": "recent"}"""))!!
        assertTrue(got.recaps.isEmpty())
    }

    @Test fun anErrorOrAnotherShapeIsNoAnswer() {
        assertNull(HerdrRecaps.from(JsonValue.parse("""{"error": "boom"}""")))
        assertNull(HerdrRecaps.from(JsonValue.parse("""{"ok": true}""")))
        assertNull(HerdrRecaps.from(null))
    }

    @Test fun sessions() {
        assertTrue(HerdrRecaps.sameSession("s1", "s1"))
        assertTrue(HerdrRecaps.sameSession("s1~b2", "s1")) // a rewound agy chat
        assertFalse(HerdrRecaps.sameSession("s1", "s2"))
        assertFalse(HerdrRecaps.sameSession(null, "s1"))
        assertFalse(HerdrRecaps.sameSession("s1", null))
    }

    @Test fun showsUnderTheGroupHoldingItsItem() {
        val groups = AgentChatGroup.grouping(chat)
        val r = HerdrRecap("r1", "x", null, "a1")
        assertEquals(mapOf("a1" to r), HerdrRecaps.byGroup(groups, listOf(r)))
        // After a step: under the steps group, which is keyed by its first.
        val s = HerdrRecap("r2", "y", null, "t2")
        assertEquals(mapOf("t1" to s), HerdrRecaps.byGroup(groups, listOf(s)))
    }

    @Test fun anItemNotLoadedShowsNone() {
        val groups = AgentChatGroup.grouping(chat)
        assertTrue(HerdrRecaps.byGroup(groups, listOf(HerdrRecap("r1", "x", null, "older-item"))).isEmpty())
        assertTrue(HerdrRecaps.byGroup(groups, emptyList()).isEmpty())
    }

    @Test fun twoForOneItemShowTheNewest() {
        val groups = AgentChatGroup.grouping(chat)
        val old = HerdrRecap("r1", "old", java.time.Instant.parse("2026-12-09T10:00:00Z"), "a2")
        val new = HerdrRecap("r2", "new", java.time.Instant.parse("2026-12-09T11:00:00Z"), "a2")
        assertEquals("r2", HerdrRecaps.byGroup(groups, listOf(new, old))["a2"]?.id)
        assertEquals("r2", HerdrRecaps.byGroup(groups, listOf(old, new))["a2"]?.id)
    }

    @Test fun theListsRowsStayTheGroups() {
        // Recaps never enter the items the rows, rail and find are read from.
        val groups = AgentChatGroup.grouping(chat)
        HerdrRecaps.byGroup(groups, listOf(HerdrRecap("r1", "x", null, "a1")))
        assertEquals(listOf("u1", "t1", "a1", "u2", "a2"), groups.map { it.id })
    }

    @Test fun throttle() {
        var now = 0L
        val t = RecapThrottle(everyMs = 60_000L) { now }
        assertTrue(t.take("p1"))
        assertFalse(t.take("p1")) // still out
        assertTrue(t.take("p2")) // each pane on its own
        t.done("p1")
        now = 59_000L
        assertFalse(t.take("p1")) // within the minute
        now = 60_000L
        assertTrue(t.take("p1"))
    }
}
