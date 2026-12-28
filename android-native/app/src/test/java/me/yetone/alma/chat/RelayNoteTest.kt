package me.yetone.alma.chat

import me.yetone.alma.support.JsonValue
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import java.util.Locale

/** What Alma writes to a lead or a commander is a chip, never a bubble of the
 *  user's (RelayNote.kt). The same texts as relay_note_test.go. */
class RelayNoteTest {
    private val one = "<lead-report> A thread of yours stopped.\n\n#1 \"小明：接口核对\" (Claude Code) finished.\nIts last reply:\n两个接口都对上了，**12 个用例全部通过**。\n\n- `go test ./api` 通过\n- 没有动数据库\nPR #7 open, CI passed (https://github.com/me/app/pull/7).\n\nNo other thread is working.\nDecide what comes next. A thread that says it is done without saying what it ran and what that showed goes back (`alma lead send #n`). </lead-report>"
    private val two = "<lead-report> 2 threads of yours stopped.\n\n#1 \"Bolt: the battle panel (desktop)\" (Codex on my.local) needs the user (a permission prompt or a question).\nIts last reply:\nThe panel is drawn.\nIt asks the user:\nMay I delete the old one?\n\n#2 \"Cleo: \"quoted\" title\" (Alma) stopped with an error.\n\n1 other thread is still working.\nDecide what comes next. </lead-report>"
    private val tell = "<legion-op id=\"op_1\">\nBolt failed. Standing orders say halt: tell no member anything new.\n</legion-op>\n\n<legion-op id=\"op_1\">\nThe user lifted the pause: carry on.\n</legion-op>"
    private val brief = "<legion-op id=\"op_1\">\nYou command the squad \"First Squad\" (formation: line) in /Users/me/app.\n\nTask: tidy the API\n</legion-op>"

    private val was = Locale.getDefault()
    @Before fun english() = Locale.setDefault(Locale.US)
    @After fun back() = Locale.setDefault(was)

    private fun message(vararg texts: String, role: String = "user", file: Boolean = false): ChatMessage {
        val parts = texts.map { JsonValue.of("type" to "text", "text" to it) } +
            if (file) listOf(JsonValue.of("type" to "file", "mediaType" to "image/png", "url" to "data:,")) else emptyList()
        return ChatMessage.from(JsonValue.of(
            "id" to "m1", "threadId" to "t1", "createdAt" to "2026-12-26T08:00:00Z",
            "message" to JsonValue.of("role" to role, "parts" to parts),
        ))!!
    }

    @Test fun reports() {
        val n = RelayNote.of(one)!!
        assertEquals(listOf("小明：接口核对"), n.threads.map { it.title })
        assertEquals("done", n.threads[0].state)
        assertTrue(n.threads[0].body, n.threads[0].body.startsWith("两个接口都对上了"))
        assertTrue(n.threads[0].body, n.threads[0].body.endsWith("\n\nPR #7 open, CI passed (https://github.com/me/app/pull/7)."))
        assertTrue("No other thread" !in n.threads[0].body && "Decide what" !in n.threads[0].body)
        assertEquals("小明：接口核对 · Done", n.title)

        val m = RelayNote.of("\n$two\n")!!
        assertEquals(listOf("Bolt: the battle panel (desktop)", "Cleo: \"quoted\" title"), m.threads.map { it.title })
        assertEquals(listOf("needs_you", "error"), m.threads.map { it.state })
        assertEquals("The panel is drawn.\n\nMay I delete the old one?", m.threads[0].body)
        assertEquals("", m.threads[1].body)
        assertEquals("2 threads reported", m.title)

        val other = RelayNote.of("<lead-report> Something new.\nMore. </lead-report>")!!
        assertEquals("Something new.\nMore.", other.body)
        assertEquals("Thread report", other.title)
    }

    @Test fun operations() {
        val t = RelayNote.of(tell)!!
        assertEquals("Bolt failed. Standing orders say halt: tell no member anything new.\n\nThe user lifted the pause: carry on.", t.body)
        assertEquals("Operation update", t.title)
        assertEquals("Operation brief", RelayNote.of(brief)!!.title)
    }

    /** Anything the user typed stays theirs. */
    @Test fun wordsOfTheUser() {
        for (s in listOf("plain", "", "why <lead-report>?", "$one\nwhat is this", "see $one", "$tell\nand go on", "<legion-op id=\"op_1\">\nnever closed")) {
            assertNull(s, RelayNote.of(s))
        }
        assertNotNull(RelayNote.of(message(one)))
        assertNull(RelayNote.of(message(one, role = "assistant")))
        assertNull(RelayNote.of(message(one, file = true)))
        assertNull(RelayNote.of(message(tell, tell)))
    }

    /** The rail's list has a message's first 400 characters. */
    @Test fun cutShort() {
        val long = "words ".repeat(40)
        assertEquals("小明：接口核对 · Done", RelayNote.shown(one.take(120)))
        assertEquals("2 threads reported", RelayNote.shown(two.take(120)))
        assertEquals("Operation update", RelayNote.shown("<legion-op id=\"op_1\">\nBolt failed. $long"))
        assertEquals("Operation brief", RelayNote.shown("<legion-op id=\"op_1\">\nYou command the squad \"First Squad\" $long"))
        assertEquals("Thread report", RelayNote.shown("<lead-report> A thread of yours stopped.\n\n#1 \"A title cut in the mid"))
        for (s in listOf("why <lead-report>?", "<lead-report> is a tag I saw", "$one\nwhat is this", "$tell\nand go on")) {
            assertEquals(s, RelayNote.shown(s))
        }
        assertEquals("2 threads reported", TurnRailMark.of("a", two).text)
    }
}
