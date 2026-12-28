package me.yetone.alma.agents

import org.junit.Assert.assertEquals
import org.junit.Test

/** A new tab's first message, sent from the new-chat page, and the chat
 *  opened minutes later: the agent had written dozens of rows under the
 *  message, only the page's last 20 were matched, and the sent bubble stayed
 *  at the bottom — the message twice. */
class HerdrUnmatchedSendsTest {
    private fun user(id: String, text: String) = HerdrChatItem(
        id = id, kind = HerdrChatItem.Kind.User, text = text, images = emptyList(), tool = null, queued = false,
        time = java.time.Instant.now(),
    )
    private fun reply(id: String) = HerdrChatItem(
        id = id, kind = HerdrChatItem.Kind.Assistant, text = "step", images = emptyList(), tool = null, queued = false,
        time = java.time.Instant.now(),
    )

    @Test fun theFirstMessageAtTheTopOfALatePageIsTaken() {
        val page = listOf(user("u1", "https://x.com/a/status/1?s=46")) + (0 until 40).map { reply("a$it") }
        val sent = listOf(user("sending-1", "https://x.com/a/status/1?s=46"))
        assertEquals(emptyList<String>(), herdrUnmatchedSends(sent, page, emptyMap()).map { it.id })
    }

    @Test fun onlyWhatCameAfterTheSendCounts() {
        val s1 = user("sending-1", "continue")
        val page = listOf(user("u1", "continue"), reply("a1"), user("u2", "other"))
        assertEquals(listOf("sending-1"), herdrUnmatchedSends(listOf(s1), page, mapOf("sending-1" to "u1")).map { it.id })
        assertEquals(emptyList<String>(), herdrUnmatchedSends(listOf(s1), page, emptyMap()).map { it.id })
        // The page starts past what the chat held: all of it came after.
        assertEquals(emptyList<String>(), herdrUnmatchedSends(listOf(s1), page, mapOf("sending-1" to "gone")).map { it.id })
    }

    /** A slash command is a notice in the transcript, and a plugin's skill
     *  typed by its own name is recorded under its full one: the sent bubble
     *  stayed beside it for the length of the hold. */
    @Test fun aRecordedCommandStandsForTheOneSent() {
        fun row(text: String, command: String = "input") = HerdrChatItem(
            id = "n1", kind = HerdrChatItem.Kind.Notice, text = text, images = emptyList(), tool = null, queued = false, command = command,
        )
        fun left(sent: String, item: HerdrChatItem) = herdrUnmatchedSends(listOf(user("sending-1", sent)), listOf(item), emptyMap()).size
        assertEquals(0, left("/hello Ann", row("/demo:hello Ann")))
        assertEquals(0, left("/demo:hello  Ann", row("/demo:hello Ann")))
        assertEquals(0, left("/compact", row("/compact")))
        assertEquals(1, left("/hello Ann", row("/demo:hello Bob")))
        assertEquals(1, left("/other:hello Ann", row("/demo:hello Ann")))
        assertEquals(1, left("/hello a:b", row("/greet a:b")))
        assertEquals(1, left("/compact", row("/compact", "output")))
        assertEquals(1, left("hello Ann", row("/demo:hello Ann")))
    }

    @Test fun eachUserMessageStandsForOneSend() {
        val sends = listOf(user("sending-1", "go on"), user("sending-2", "go  on"))
        val one = listOf(user("u1", "go on"))
        assertEquals(listOf("sending-2"), herdrUnmatchedSends(sends, one, emptyMap()).map { it.id })
        assertEquals(emptyList<String>(), herdrUnmatchedSends(sends, one + user("u2", "go on"), emptyMap()).map { it.id })
    }

    /** Claude Code writes a paste down in `<pasted_content>` tags. */
    @Test fun aPastedFirstMessageIsShownOnce() {
        val said = "帮忙合并一波哈\n\nhttps://github.com/a/b/pull/42\nhttps://github.com/a/b/pull/46"
        val page = listOf(user("u1", "<pasted_content id=\"cb24\">\n$said\n</pasted_content id=\"cb24\">"), reply("a1"))
        assertEquals(emptyList<String>(), herdrUnmatchedSends(listOf(user("sending-1", said)), page, emptyMap()).map { it.id })
    }

    /** A picture goes out as its path and comes back as `[Image #1]`. */
    @Test fun aPictureNamedByTheAgentIsTheOneSent() {
        val path = "\"/Users/y/Library/Application Support/alma/herdr/uploads/20261219-122725-bb5f939c.png\""
        val sends = listOf(user("sending-1", "$path 看看这个"), user("sending-2", "$path /home/y/alma/herdr/uploads/1/b.JPG"))
        fun left(sent: List<HerdrChatItem>, vararg said: String) =
            herdrUnmatchedSends(sent, said.mapIndexed { i, t -> user("u$i", t) }, emptyMap()).map { it.id }
        assertEquals(listOf("sending-2"), left(sends, "[Image #1] 看看这个"))
        assertEquals(emptyList<String>(), left(sends, "[Image #1] 看看这个", "[Image #2] [Image #3]"))
        assertEquals("one picture isn't two", listOf("sending-2"), left(sends.drop(1), "[Image #1]"))
        // The path kept as it was; other words, or another file, are told apart.
        assertEquals(emptyList<String>(), left(sends.take(1), "$path 看看这个"))
        assertEquals(listOf("sending-1"), left(sends.take(1), "[Image #1] 别的"))
        assertEquals(listOf("sending-3"), left(listOf(user("sending-3", "/tmp/a.png")), "/tmp/b.png"))
    }
}
