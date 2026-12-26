package me.yetone.alma.agents

import me.yetone.alma.networking.HttpResponse
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Test

/** Archived chats: GET /api/herdr/archive read into the list, and which
 *  chats can be archived. */
class AgentArchiveTest {
    private val answer = """
        {"settings":{"enabled":false},
         "chats":[
           {"id":"old","archived_at":1700000000000,"reason":"auto","workspace_id":"w1","workspace":"alma","folder":"/x/alma",
            "tab":"3","title":"","agent":"codex","session":"s1","cwd":null,"args":[],"last_active_at":null},
           {"id":"new","archived_at":1700000600000,"reason":"manual","workspace_id":"w2","workspace":"site","folder":null,
            "tab":"Docs","title":"Fix the footer","agent":"claude","session":"s2","cwd":"/x/site","args":["--model","opus"],"last_active_at":1699990000000},
           {"archived_at":1700000700000,"agent":"claude"}
         ]}
    """.trimIndent()

    @Test fun readsTheListNewestFirst() {
        val a = HerdrArchive.from(JsonValue.parse(answer))!!
        // A chat without an id can't be reopened or forgotten: it is left out.
        assertEquals(listOf("new", "old"), a.chats.map { it.id })
        val c = a.chats[0]
        assertEquals(1_700_000_600_000L, c.archivedAt)
        assertEquals("manual", c.reason)
        assertEquals("w2", c.workspaceID)
        assertEquals("site", c.workspace)
        assertNull(c.folder)
        assertEquals("/x/site", c.cwd)
        assertEquals(listOf("--model", "opus"), c.args)
        assertEquals(1_699_990_000_000L, c.lastActiveAt)
        assertNull(a.chats[1].cwd)
        assertNull(a.chats[1].lastActiveAt)
    }

    @Test fun anAnswerThatIsNotTheArchiveIsNone() {
        assertNull(HerdrArchive.from(JsonValue.parse("""{"error":"not found"}""")))
        assertNull(HerdrArchive.from(JsonValue.parse("""{"settings":{"enabled":true}}""")))
        assertNull(HerdrArchive.from(null))
    }

    @Test fun anOldComputersAutoArchiveSettingsAreIgnored() {
        // The computer never archives by itself now (postmortem/356): its
        // settings, old or new, aren't read; the list is all there is.
        val a = HerdrArchive.from(JsonValue.parse("""{"settings":{"enabled":true,"max_tabs":6,"idle_hours":3},"chats":[]}"""))!!
        assertEquals(HerdrArchive(emptyList()), a)
    }

    @Test fun aRowIsNamedByItsTitleThenItsTabThenItsAgent() {
        fun chat(title: String, tab: String, agent: String = "claude") =
            ArchivedChat.from(JsonValue.of("id" to "x", "title" to title, "tab" to tab, "agent" to agent))!!
        assertEquals("Fix the footer", chat("Fix the footer", "Docs").displayName)
        assertEquals("Docs", chat("  ", "Docs").displayName)
        // herdr labels an unnamed tab with its number, which says nothing.
        assertEquals("Claude Code", chat("", "3").displayName)
        assertEquals("Codex", chat("", "Tab 2", "codex").displayName)
        assertEquals("mystery", chat("", "", "mystery").displayName)
    }

    @Test fun onlyAgentsWhoseSessionsOpenAgainCanBeArchived() {
        val snap = HerdrSnapshot.from(
            JsonValue.of(
                "workspaces" to JsonValue.Arr(listOf(JsonValue.of("workspace_id" to "w1", "label" to "alma"))),
                "tabs" to JsonValue.Arr(listOf("t1", "t2", "t3").map { JsonValue.of("tab_id" to it, "workspace_id" to "w1") }),
                "panes" to JsonValue.Arr(
                    listOf(
                        JsonValue.of("pane_id" to "shell", "workspace_id" to "w1", "tab_id" to "t1"),
                        JsonValue.of("pane_id" to "omp", "workspace_id" to "w1", "tab_id" to "t1", "agent" to "omp"),
                        JsonValue.of("pane_id" to "amp", "workspace_id" to "w1", "tab_id" to "t2", "agent" to "amp"),
                        JsonValue.of("pane_id" to "bare", "workspace_id" to "w1", "tab_id" to "t3"),
                    ),
                ),
            ),
        )
        assertEquals("omp", HerdrArchive.archivablePane(snap, snap.tab("t1")!!)?.id)
        assertNull(HerdrArchive.archivablePane(snap, snap.tab("t2")!!))
        assertNull(HerdrArchive.archivablePane(snap, snap.tab("t3")!!))
        assertFalse("amp" in HerdrArchive.AGENTS)
    }

    @Test fun errorsReadTheirMessage() {
        assertEquals("the agent has no session to open again", archiveError(JsonValue.parse("""{"error":{"code":"no_agent_session","message":"the agent has no session to open again"}}""")))
        assertEquals("busy", archiveError(JsonValue.parse("""{"error":{"code":"busy"}}""")))
        assertEquals("plain", archiveError(JsonValue.parse("""{"error":"plain"}""")))
        assertNull(archiveError(JsonValue.parse("""{"chat":{"id":"x"}}""")))
    }

    @Test fun groupsByWorkspace() {
        val chats = HerdrArchive.from(JsonValue.parse(answer))!!.chats
        val snap = HerdrSnapshot(workspaces = listOf(HerdrWorkspace("w2", "site", 1), HerdrWorkspace("w1", "alma", 3)))
        // Every workspace: each under its own heading, in the computer's order.
        assertEquals(listOf("site" to listOf("new"), "alma" to listOf("old")),
            archiveGroups(chats, null, snap).map { it.label to it.chats.map { c -> c.id } })
        // One workspace: only its chats.
        assertEquals(listOf("old"), archiveGroups(chats, snap.workspaces[1], snap).single().chats.map { it.id })
        // A workspace herdr no longer has: by its label, after the others.
        val gone = HerdrSnapshot(workspaces = listOf(HerdrWorkspace("w7", "alma", 0)))
        assertEquals(listOf("alma" to listOf("old"), "site" to listOf("new")),
            archiveGroups(chats, null, gone).map { it.label to it.chats.map { c -> c.id } })
        assertEquals(listOf("old"), archiveGroups(chats, gone.workspaces[0], gone).single().chats.map { it.id })
    }

    /** A search finds a chat by its name, by its workspace where the list
     *  shows those, or by what was said in it (X: @nomad223001). */
    @Test fun aSearchFindsByNameWorkspaceAndWords() {
        val a = HerdrArchive.from(JsonValue.parse("""{"chats":[
            {"id":"a","archived_at":3,"workspace":"alma","title":"Fix the Café page","agent":"claude"},
            {"id":"b","archived_at":2,"workspace":"alma","title":"Relay","agent":"claude"},
            {"id":"c","archived_at":1,"workspace":"site","title":"Footer","agent":"codex"}]}"""))!!
        val all = archiveGroups(a.chats, null, HerdrSnapshot.empty)
        fun ids(q: String, said: Map<String, String> = emptyMap(), workspaces: Boolean = true) =
            foundInArchive(all, q, said, workspaces).flatMap { it.chats }.map { it.id }
        assertEquals(listOf("a", "b", "c"), ids(""))
        assertEquals(listOf("a"), ids("cafe fix"))
        assertEquals(listOf("c"), ids("site"))
        assertEquals(emptyList<String>(), ids("site", workspaces = false))
        assertEquals(listOf("b"), ids("timeout", mapOf("b" to "…a timeout of 8 s…")))
        // A workspace with nothing found leaves no heading.
        assertEquals(listOf("site"), foundInArchive(all, "footer", emptyMap(), true).map { it.label })
    }

    /** The search's answer, and why it may lack a chat. */
    @Test fun theSearchsAnswer() {
        fun hits(status: Int, body: String) = ArchiveHits.from(HttpResponse(status, emptyMap(), body.toByteArray()))
        val found = hits(200, """{"hits":[{"id":"a","snippet":"the relay retries"},{"id":"b"}],"cut":true}""")
        assertEquals(mapOf("a" to "the relay retries"), found.said)
        assertEquals(ArchiveHits.Unread.Cut, found.unread)
        assertNull(hits(200, """{"hits":[],"cut":false}""").unread)
        // An Alma from before the search.
        assertEquals(ArchiveHits.Unread.Outdated, hits(404, "Cannot POST /api/herdr/archive/search").unread)
        assertEquals(ArchiveHits.Unread.Failed, hits(502, "").unread)
        // Typing on keeps only the hits the longer query still matches.
        assertEquals(1, found.still("relay re").said.size)
        assertEquals(0, found.still("relay stops").said.size)
    }
}
