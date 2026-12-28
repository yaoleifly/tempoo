package me.yetone.alma.app
import me.yetone.alma.chat.ChatThread
import me.yetone.alma.networking.ApiError
import me.yetone.alma.support.JsonValue
import org.junit.Assert.*; import org.junit.Test
class ArchivePickedTest {
    private fun chat(id: String, parent: String? = null, status: String? = null, gen: Boolean = false) = ChatThread.from(JsonValue.of(
        "id" to id, "title" to id, "createdAt" to "2026-01-01T00:00:00Z", "updatedAt" to "2026-01-01T00:00:00Z", "isGenerating" to gen,
        "metadata" to buildMap<String, Any?> { if (parent != null) put("leadParentId", parent); if (status != null) put("gtdStatus", status) },
    ))!!
    @Test fun leadsFirstAndCanArchive() {
        val tree = listOf(chat("g", "k"), chat("k", "l"), chat("l"), chat("x"))
        assertEquals(listOf("l", "g"), leadsFirst(tree, setOf("g", "l"))); assertEquals(listOf("l", "k", "g"), leadsFirst(tree, setOf("g", "k", "l")))
        assertEquals(listOf("k", "x"), leadsFirst(tree, setOf("x", "k", "gone"))); assertEquals(2, leadsFirst(listOf(chat("a", "b"), chat("b", "a")), setOf("a", "b")).size)
        assertEquals(setOf("g", "k", "l"), withLeadsAbove(tree, setOf("g"))); assertEquals(setOf("l"), withLeadsAbove(tree, setOf("l"))); assertEquals(emptySet<String>(), withLeadsAbove(tree, emptySet()))
        assertEquals(setOf("a", "b"), withLeadsAbove(listOf(chat("a", "b"), chat("b", "a")), setOf("a")))
        assertTrue(archivable(chat("ok"), false)); assertFalse(archivable(chat("ok"), true)); assertFalse(archivable(chat("arc", status = "archived"), false)); assertFalse(archivable(chat("busy", gen = true), false))
    }

    @Test fun aGeneratingChildKeepsEveryLeadOutOfTheArchiveBatch() {
        val tree = listOf(chat("top"), chat("lead", "top"), chat("kid", "lead", gen = true), chat("idle"))
        val held = withLeadsAbove(tree, emptySet())
        assertEquals(listOf("idle"), tree.filter { archivable(it, it.id in held) }.map { it.id })
        val settled = tree.map { if (it.id == "kid") it.copy(isGenerating = false) else it }
        assertTrue(withLeadsAbove(settled, emptySet()).isEmpty())
    }

    @Test fun aLiveTurnHoldsBothBranchesOfAChangingLeadTree() {
        val tree = listOf(chat("top"), chat("lead", "top"), chat("kid", "lead"), chat("other"))
        val live = mapOf("kid" to "other", "top" to "kid")
        assertEquals(setOf("kid", "other", "lead", "top"), withLeadsAbove(tree, setOf("kid"), live))
        assertTrue(withLeadsAbove(tree, emptySet(), live).isEmpty())
    }

    @Test fun aLeadWaitsUntilItsWorkIsKnown() {
        val tree = listOf(chat("top"), chat("kid", "top"), chat("loose"))
        assertEquals(setOf("top"), withLeadsAbove(tree, emptySet(), known = false))
        assertTrue(withLeadsAbove(tree, emptySet(), known = true).isEmpty())
        // One whose child is known by the live link only waits too.
        assertEquals(setOf("top", "loose"), withLeadsAbove(tree, emptySet(), mapOf("other" to "loose"), known = false))
        assertTrue(noLeadsHere(ApiError(404, ""))); assertFalse(noLeadsHere(ApiError(500, ""))); assertFalse(noLeadsHere(java.io.IOException()))
    }
}
