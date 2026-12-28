package me.yetone.alma.threads

import me.yetone.alma.chat.ChatThread
import me.yetone.alma.chat.ThreadLabel
import me.yetone.alma.support.JsonValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

/** The GTD layout groups as the desktop's GTD sidebar (sidebar_gtd.go):
 *  Favorites (pinned by order, then newest), the statuses that hold a chat
 *  (unset is Inbox), then every label in its order, empty or not. */
class GtdSectionsTest {
    private fun t(id: String, day: Int, status: String? = null, labels: List<String> = emptyList(), fav: Boolean = false, pinned: Double? = null): ChatThread {
        val meta = buildMap<String, Any?> {
            if (status != null) put("gtdStatus", status)
            if (labels.isNotEmpty()) put("labelIds", labels)
        }
        val json = buildMap<String, Any?> {
            put("id", id); put("updatedAt", "2026-01-%02dT00:00:00Z".format(day)); put("createdAt", "2026-01-01T00:00:00Z")
            put("isFavorited", fav); put("metadata", meta)
            if (pinned != null) { put("isFavoritePinned", true); put("favoritePinnedOrder", pinned) }
        }
        return ChatThread.from(JsonValue.of(*json.entries.map { it.key to it.value }.toTypedArray()))!!
    }

    @Test fun sectionsMirrorTheDesktopSidebar() {
        val threads = listOf(
            t("a", 1),
            t("b", 5, "done", listOf("l1")),
            t("c", 3, "todo", fav = true),
            t("d", 2, "todo", listOf("l1", "gone"), fav = true, pinned = 1.0),
            t("e", 4, fav = true, pinned = 2.0),
        )
        val labels = listOf(ThreadLabel("l2", "Two", "#00ff00", 2), ThreadLabel("l1", "One", "#ff0000", 1))
        val s = ThreadGrouping.gtdSections(threads, labels)
        assertEquals(listOf("favorites", "status-inbox", "status-todo", "status-done", "label-l1", "label-l2"), s.map { it.id })
        assertEquals(listOf("e", "d", "c"), s[0].threads.map { it.id })
        assertEquals(listOf("e", "a"), s[1].threads.map { it.id })
        assertEquals(listOf("c", "d"), s[2].threads.map { it.id })
        assertEquals(listOf("b", "d"), s[4].threads.map { it.id })
        assertTrue(s[5].threads.isEmpty())
    }

    @Test fun aSectionFoldsAtTwenty() {
        val threads = (1..25).map { t("t$it", 1) }
        val (shown, hidden) = ThreadGrouping.folded(threads, revealed = false, openId = null, limit = ThreadGrouping.GTD_LIMIT)
        assertEquals(20, shown.size)
        assertEquals(5, hidden)
    }

    @Test fun leadNestingAndLiveInProgressGtd() {
        fun mk(id: String, day: Int, status: String? = null, generating: Boolean = false, leadParentId: String? = null): ChatThread {
            val meta = buildMap<String, Any?> {
                if (status != null) put("gtdStatus", status)
                if (leadParentId != null) put("leadParentId", leadParentId)
            }
            return ChatThread.from(JsonValue.of(
                "id" to id,
                "updatedAt" to "2026-01-%02dT00:00:00Z".format(day),
                "createdAt" to "2026-01-01T00:00:00Z",
                "isGenerating" to generating,
                "metadata" to meta,
            ))!!
        }
        val threads = listOf(
            mk("run", 6, generating = true),
            mk("k1", 5, leadParentId = "lead"),
            mk("kTodo", 4, status = "todo", leadParentId = "lead"),
            mk("lead", 3),
            mk("idle", 1),
        )
        val sections = ThreadGrouping.gtdSections(threads, emptyList(), activeLeadIds = setOf("lead"))
        assertEquals(listOf("status-inbox", "status-todo", "status-in_progress"), sections.map { it.id })
        assertEquals(listOf("idle"), sections[0].threads.map { it.id })
        assertEquals(listOf("kTodo"), sections[1].threads.map { it.id })
        val nested = ThreadGrouping.nested(sections[2].threads)
        assertEquals(listOf("run:0", "lead:0", "k1:1"), nested.map { "${it.thread.id}:${it.depth}" })
    }

    @Test fun activeSubagentKeepsInboxThreadInProgressAndRespectsPersistedStatus() {
        fun mk(id: String, day: Int, status: String? = null, leadParentId: String? = null): ChatThread {
            val meta = buildMap<String, Any?> {
                if (status != null) put("gtdStatus", status)
                if (leadParentId != null) put("leadParentId", leadParentId)
            }
            return ChatThread.from(JsonValue.of(
                "id" to id,
                "updatedAt" to "2026-01-%02dT00:00:00Z".format(day),
                "createdAt" to "2026-01-01T00:00:00Z",
                "isGenerating" to false,
                "metadata" to meta,
            ))!!
        }
        val threads = listOf(
            mk("sub", 5),
            mk("subDone", 4, status = "done"),
            mk("kidOfSub", 3, leadParentId = "sub"),
            mk("idle", 1),
        )
        val sections = ThreadGrouping.gtdSections(threads, emptyList(), subagentWorkingIds = setOf("sub", "subDone"))
        assertEquals(listOf("status-inbox", "status-in_progress", "status-done"), sections.map { it.id })
        assertEquals(listOf("idle"), sections[0].threads.map { it.id })
        assertEquals(listOf("sub", "kidOfSub"), sections[1].threads.map { it.id })
        assertEquals(listOf("subDone"), sections[2].threads.map { it.id })

        val unseen = mapOf(
            "sub" to java.time.Instant.parse("2026-01-05T00:00:00Z"),
            "idle" to java.time.Instant.parse("2026-01-01T00:00:00Z"),
        )
        val newReplies = NewReplies.section(threads, unseen, searching = false, workingIds = setOf("sub"))
        assertEquals(listOf("idle"), newReplies.map { it.id })
    }
}
