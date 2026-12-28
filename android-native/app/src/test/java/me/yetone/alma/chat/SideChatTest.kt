package me.yetone.alma.chat

import java.io.File
import kotlinx.coroutines.runBlocking
import me.yetone.alma.agents.AgentCommand
import me.yetone.alma.agents.HerdrRewind
import me.yetone.alma.networking.AlmaApi
import me.yetone.alma.networking.Backend
import me.yetone.alma.networking.BackendSocket
import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.support.JsonValue
import me.yetone.alma.support.L10n
import org.junit.Assert.*
import org.junit.Test
import java.time.Instant

/** Side chats: what one is, what its turns may do, and what is asked of the
 *  computer. Same cases as iOS's SideChatTests. */
class SideChatTest {
    private fun json(s: String) = JsonValue.parse(s)!!

    private val session = SideAgent("local", "p1", "s-1", "Claude", "/work/app", "Fix the archive")

    @Test fun whatAThreadIsBeside() {
        assertNull(SideChat.of(json("""{"labelIds":["l1"]}""")))
        assertNull(SideChat.of(null))
        assertEquals(SideChat(SideRecord("t1", 4, true)), SideChat.of(json("""{"side":{"parent":"t1","base":4,"run":true}}""")))
        // Made by a desktop from before the record was shared: its session
        // still says what it is beside, and it runs nothing.
        assertEquals(SideChat(SideRecord("agent:local:s-1"), session), SideChat.of(JsonValue.of("sideChat" to session.json)))
        assertEquals("agent:local:s-1", session.parent)
        assertEquals(SideRecord("t1"), SideRecord.from(json("""{"parent":"t1","base":-3}""")))
    }

    private fun turn(side: SideChat, context: String? = null): Map<String, JsonValue> =
        linkedMapOf<String, JsonValue>("tools" to JsonValue.wrap(listOf("__auto__"))).also { side.turn(context).apply(it) }

    @Test fun aTurnReadsUnlessItMayRun() {
        val reads = turn(SideChat(SideRecord("t1")))
        assertEquals(true, reads["readOnly"]?.bool)
        assertEquals(listOf("Read", "Grep", "Glob"), reads["tools"]?.array?.map { it.string })
        assertEquals(0, reads["enabledMCPServerIds"]?.array?.size)
        assertNull(reads["ephemeralContext"])

        val runs = turn(SideChat(SideRecord("t1", run = true)))
        assertNull(runs["readOnly"])
        assertEquals(listOf("__auto__"), runs["tools"]?.array?.map { it.string })
    }

    @Test fun aSessionOnAnotherComputerHasNoToolsWhateverItsSwitchSays() {
        val away = SideChat(SideRecord("agent:mac2:s-1", run = true), session.copy(host = "mac2", away = true))
        assertFalse(away.canRun)
        val t = turn(away, "the session")
        assertEquals(true, t["noTools"]?.bool)
        assertEquals(0, t["tools"]?.array?.size)
        assertEquals("the session", t["ephemeralContext"]?.string)
        assertNull(t["readOnly"])
    }

    @Test fun theCopiesAreNotItsOwn() {
        val s = SideChat(SideRecord("t1", base = 6))
        assertEquals(6, s.copies(earlier = 0, held = 9))
        assertEquals(2, s.copies(earlier = 4, held = 5))
        assertEquals(0, s.copies(earlier = 8, held = 5))
        assertEquals(3, s.copies(earlier = 0, held = 3))
    }

    @Test fun theCommand() {
        assertEquals("", SideChat.command("/side"))
        assertEquals("why this port?", SideChat.command("  /side why this port? "))
        assertEquals("why", SideChat.command("/btw\nwhy"))
        for (other in listOf("", "side", "/sides", "/side-by-side", "say /side", "/bt")) assertNull(other, SideChat.command(other))
        // An agent has a /btw of its own.
        assertNull(SideChat.command("/btw why", listOf("/side")))
    }

    @Test fun itsTitleIsTheFirstLineWithWords() {
        assertEquals("Why this port?", SideChat.name("\n  \n## Why   this port?\nmore"))
        assertEquals("", SideChat.name(" \n"))
        val long = SideChat.name("🐙".repeat(80))
        assertEquals("🐙".repeat(60) + "…", long)
    }

    private fun said(id: String, role: MessageRole, text: String, meta: String = "{}") = ChatMessage(
        id, "s", role, listOf(Part.from(JsonValue.of("type" to "text", "text" to text))), MessageMetadata(json(meta)), Instant.EPOCH,
    )

    @Test fun whatIsBroughtBack() {
        val out = SideChat.transcript(listOf(
            said("u1", MessageRole.User, "Why this port? "), said("a1", MessageRole.Assistant, "It is the default."),
            said("e", MessageRole.Assistant, "  "),
        ))
        assertEquals("User: Why this port?\n\nAssistant: It is the default.", out.text)
        assertEquals("Why this port?", out.question)
        assertEquals("a1", out.lastId)
        assertTrue(SideChat.backed("x").startsWith("From a side chat about this session:\n\nx"))
        assertTrue(SideChat.backed("y".repeat(SideChat.BACK_MAX + 5)).endsWith("y…"))
    }

    @Test fun aSessionThatCannotBeReadIsSaidSo() {
        val never = SideChat.unread(session, null)
        assertTrue(never, never.contains("Claude, \"Fix the archive\", in the folder /work/app"))
        assertTrue(never.contains("could not be read just now"))
        assertTrue(SideChat.unread(session, "as it was").endsWith("\n\nas it was"))
    }

    /** Answers by path, and keeps what was asked. */
    private class Computer(val answers: Map<String, Pair<Int, String>>) : Backend {
        val asked = ArrayList<Triple<String, String, JsonValue?>>()
        override val displayName = "test"
        override val isEncrypted = false
        override suspend fun request(method: String, path: String, headers: Map<String, String>, body: ByteArray?): HttpResponse {
            asked += Triple(method, path, body?.let { JsonValue.parse(it) })
            val (status, text) = answers["$method ${path.substringBefore('?')}"] ?: (404 to "{}")
            return HttpResponse(status, mapOf("content-type" to "application/json"), text.toByteArray())
        }
        override suspend fun stream(method: String, path: String, headers: Map<String, String>, body: ByteArray?) = throw IllegalStateException("no")
        override suspend fun socket(path: String): BackendSocket = throw IllegalStateException("no")
        override suspend fun shutdown() {}
    }

    @Test fun theOnesThereAre() = runBlocking {
        val c = Computer(mapOf("GET /api/side-chats" to (200 to """[
            {"id":"b","title":"Why","parent":"agent:local:s-1","base":0,"run":true,"isGenerating":true,"updatedAt":"2026-12-28T10:00:00.000Z",
             "sideChat":{"host":"local","pane":"p1","session":"s-1","agent":"Claude","cwd":"/work/app","title":"Fix the archive"}},
            {"title":"no id","parent":"t1"}]""")))
        val rows = AlmaApi(c).sideChats("agent:local:s-1")!!
        assertEquals("/api/side-chats?parent=agent%3Alocal%3As-1", c.asked.single().second)
        assertEquals(listOf("b"), rows.map { it.id })
        assertEquals(SideChat(SideRecord("agent:local:s-1", 0, true), session), rows[0].side)
        assertTrue(rows[0].isGenerating)
        // An Alma that keeps no such list is not a failure.
        assertNull(AlmaApi(Computer(emptyMap())).sideChats("t1"))
    }

    @Test fun theSwitchIsKeptWithTheThreadAndDoesNotMoveItInTheList() = runBlocking {
        val c = Computer(mapOf("PUT /api/threads/b" to (200 to """{"id":"b"}""")))
        AlmaApi(c).saveSide("b", SideRecord("t1", 4, true))
        val body = c.asked.single().third!!
        assertEquals(true, body["skipUpdatedAt"]?.bool)
        assertEquals(SideRecord("t1", 4, true), SideRecord.from(body["metadata"]?.get("side")))
    }

    @Test fun theSessionIsReadForAQuestion() = runBlocking {
        fun at(status: Int, body: String) = Computer(mapOf("GET /api/herdr/chat/context" to (status to body)))
        val c = at(200, """{"session_id":"s-1","text":" the session ","items":3}""")
        assertEquals("the session", SideContext.read(c, "p1", files = true))
        assertEquals("/api/herdr/chat/context?pane=p1&files=1", c.asked.single().second)
        // A failed read, an older Alma, and one with nothing in it.
        assertNull(SideContext.read(at(200, """{"error":"no transcript"}"""), "p1", files = false))
        assertNull(SideContext.read(at(404, "{}"), "p1", files = false))
        assertNull(SideContext.read(at(200, """{"text":""}"""), "p1", files = false))
    }

    @Test fun anAgentsCommandsHaveItOnce() {
        val own = listOf(AgentCommand("compact", "Compact"), AgentCommand("side", "its own"))
        assertEquals(own, HerdrRewind.withSide(own, offered = false))
        val with = HerdrRewind.withSide(own, offered = true)
        assertEquals(listOf("compact", "side"), with.map { it.name })
        assertEquals("Ask about this session without interrupting the agent", with.last().description)
    }

    @Test fun itSpeaksEveryLanguage() {
        val keys = listOf(
            "Side Chat", "Side Chats", "Side chat: %@", "New Side Chat", "Earlier Side Chats", "Delete Side Chat", "Delete this side chat?",
            "Bring Back", "Can run commands", "Ask in Side Chat", "Ask a side question…",
            "Ask a side question with this chat's context, apart from it",
            "Ask follow-up questions here without interrupting the main chat", "Ask about this session without interrupting %@",
            "Ask about this session without interrupting the agent", "Side chats cannot start side chats.",
            "Side chats start after the first message.", "The rest of this side chat couldn't be loaded.",
            "Update Alma on your computer to use side chats here.",
        )
        for (l in listOf("zh-Hans", "zh-Hant", "ko")) {
            val t = L10n.Table().apply { for (f in listOf("$l.strings", "$l.android.strings")) load(File("src/main/assets/l10n/$f").readText()) }
            for (k in keys) assertNotEquals("$l: $k", k, t.lookup(k) ?: k)
        }
    }
}
