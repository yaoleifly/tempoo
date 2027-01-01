package me.yetone.alma.threads

import me.yetone.alma.chat.ChatThread
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Test

/** A Lead's chats fold under it as on the desktop (lead_nest.go); the open
 *  chat and the Leads above it stay (Discord: jym). */
class LeadFoldTest {
    private fun t(id: String, parent: String? = null): ChatThread {
        val meta = buildMap<String, Any?> { if (parent != null) put("leadParentId", parent) }
        return ChatThread.from(JsonValue.of(
            "id" to id, "updatedAt" to "2026-01-01T00:00:00Z", "createdAt" to "2026-01-01T00:00:00Z", "metadata" to meta,
        ))!!
    }

    private val list = listOf(t("lead"), t("k1", "lead"), t("sub", "k1"), t("k2", "lead"), t("other"))
    private fun ids(xs: List<ThreadGrouping.NestedThread>) = xs.map { "${it.thread.id}:${it.depth}:${it.kids}" }

    @Test fun countsKids() {
        assertEquals(listOf("lead:0:2", "k1:1:1", "sub:2:0", "k2:1:0", "other:0:0"), ids(ThreadGrouping.nested(list)))
    }

    @Test fun foldsALeadsChats() {
        val n = ThreadGrouping.nested(list)
        assertEquals(listOf("lead:0:2", "other:0:0"), ids(ThreadGrouping.foldLeads(n, { true }, null)))
        assertEquals(ids(n), ids(ThreadGrouping.foldLeads(n, { false }, null)))
        // Only the inner Lead folded.
        assertEquals(listOf("lead:0:2", "k1:1:1", "k2:1:0", "other:0:0"), ids(ThreadGrouping.foldLeads(n, { it.thread.id == "k1" }, null)))
    }

    /** A routine's run you wrote in sits under its conversation, in sight even
     *  with "fold a Lead's chats" on (X: @bxgz233). */
    @Test fun aRunYouWroteInStartsInSight() {
        val run = ChatThread.from(JsonValue.of(
            "id" to "run", "metadata" to mapOf("isCron" to true, "cronFor" to "home", "cronFollowUp" to true),
        ))!!
        val n = ThreadGrouping.nested(listOf(run, t("home"), t("lead"), t("k1", "lead")))
        assertEquals(listOf("home:0:1", "run:1:0", "lead:0:1", "k1:1:0"), ids(n))
        assertEquals(listOf("lead"), n.filter { it.isLead }.map { it.thread.id })
        assertEquals(listOf("home:0:1", "run:1:0", "lead:0:1"), ids(ThreadGrouping.foldLeads(n, { it.isLead }, null)))
        assertEquals(listOf("home:0:1", "lead:0:1"), ids(ThreadGrouping.foldLeads(n, { true }, null)))
    }

    @Test fun keepsTheOpenChatAndItsLeads() {
        val n = ThreadGrouping.nested(list)
        assertEquals(listOf("lead:0:2", "k1:1:1", "sub:2:0", "other:0:0"), ids(ThreadGrouping.foldLeads(n, { true }, "sub")))
        assertEquals(listOf("lead:0:2", "k2:1:0", "other:0:0"), ids(ThreadGrouping.foldLeads(n, { true }, "k2")))
    }
}
